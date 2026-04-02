import json
import uuid
from typing import Dict, Any, List

# --- FILE PATHS (Adjust these if your files are named differently) ---
TRACKS_INPUT_FILE = 'tracks.json'
OUTLINES_INPUT_FILE = 'sample_outlines.json' # Using the file name previously discussed

TRACKS_OUTPUT_FILE = 'updated_tracks_uuid.json'
CONFIGS_OUTPUT_FILE = 'updated_configs_uuid.json'
OUTLINES_OUTPUT_FILE = 'updated_outlines_uuid.json'

# List of fields expected inside the track['configuration'] dictionary
# These fields will be moved into the 'config_metadata' JSONB field, 
# with 'name' being used to populate the top-level 'config_name'.
CONFIG_FIELDS_TO_EXTRACT = [
    'id', 'trackId', 'name', 'default', 'official', 'deleted', 
    'bridgeToGate', 'hillClimb', 'hillClimbWithoutStart', 'startLine', 
    'splitLines', 'finishLine', 'corners', 'length', 'sampleDrivingLine'
]

# NOTE: The generate_uuid_mapping function is no longer strictly used in the main logic, 
# but kept here for potential future use or modularity.
def generate_uuid_mapping(data: List[Dict[str, Any]], key_field: str) -> Dict[str, str]:
    """Generates a map from old IDs to new UUIDs."""
    id_map = {}
    for item in data:
        old_id = str(item.get(key_field))
        if old_id and old_id not in id_map:
            id_map[old_id] = str(uuid.uuid4())
    return id_map

def migrate_data():
    """
    Loads track and outline data, generates UUIDs for all entities (Track, Config, Outline),
    and enforces consistency across the primary and foreign keys for the new 3-table schema.
    It correctly extracts detailed configuration data from the 'tracks' object.
    """
    try:
        # 1. Load Data
        with open(TRACKS_INPUT_FILE, 'r') as f:
            tracks_data = json.load(f)
            # Assuming tracks.json is an array of track objects, or an object with a 'tracks' key
            if isinstance(tracks_data, dict) and 'tracks' in tracks_data:
                tracks = tracks_data['tracks']
            elif isinstance(tracks_data, list):
                tracks = tracks_data
            else:
                print(f"Error: Could not parse tracks data from {TRACKS_INPUT_FILE}")
                return

        with open(OUTLINES_INPUT_FILE, 'r') as f:
            outlines_data = json.load(f)
            # Assuming outlines.json is an array of outline objects, or an object with an 'outlines' key
            if isinstance(outlines_data, dict) and 'outlines' in outlines_data:
                outlines = outlines_data['outlines']
            elif isinstance(outlines_data, list):
                outlines = outlines_data
            else:
                print(f"Error: Could not parse outlines data from {OUTLINES_INPUT_FILE}")
                return

    except FileNotFoundError as e:
        print(f"Error: Input file not found: {e.filename}. Please ensure both {TRACKS_INPUT_FILE} and {OUTLINES_INPUT_FILE} exist.")
        return
    except json.JSONDecodeError:
        print(f"Error: Failed to decode JSON from one of the files.")
        return

    # --- MAPPING STRUCTURES ---
    track_id_map: Dict[str, str] = {}    # Old Track ID -> New Track UUID
    config_id_map: Dict[str, str] = {}   # Old Track ID -> New Config UUID (1:1 inferred mapping)
    new_configs: List[Dict[str, Any]] = []

    # 2. Process Tracks and Extract/Infer Default Configurations
    print("Processing Tracks and generating new UUIDs...")
    new_tracks = []
    
    for track in tracks:
        old_track_id = str(track.get('id'))
        
        if not old_track_id:
            print(f"Warning: Skipping track due to missing 'id' field: {track}")
            continue

        # --- CONFIGURATION EXTRACTION AND MIGRATION ---
        
        # 1. Extract config data from the original track object
        config_data = track.get('configurations', None)
        if config_data == None:
            print(f"Warning: Skipping track due to missing 'configurations' field: {old_track_id}")
            continue
        
        if track["deleted"] == True or track["country"] != "United States":
            continue

        del track["deleted"]
        del track["modifiedOn"]

        # Generate UUID for the Track entity
        new_track_uuid = str(uuid.uuid4())
        track_id_map[old_track_id] = new_track_uuid

        # 2. Create the new Track object (without the 'configuration' key)
        new_track = track.copy()
        new_track['id'] = new_track_uuid
        new_track['name'] = new_track["name"].strip()
        
        # IMPORTANT: Remove 'configuration' key from the parent track object
        if 'configurations' in new_track:
            del new_track['configurations']

        new_tracks.append(new_track)
        
        for configuration in config_data:
            # 3. INFER CONFIGURATION: Create the configuration for this track
            new_config_uuid = str(uuid.uuid4())
            config_id_map[old_track_id] = new_config_uuid 

            metadata_to_store = {}

            # if isinstance(configuration, dict):
                # print("yes")
            # Use a copy of config_data to safely remove items as we process them
            temp_configuration = configuration.copy()
            
            # 1. Extract the primary configuration name
            config_name = temp_configuration.pop('name', "")
            if config_name == "":
                config_name = "Default" 
            else:
                config_name = config_name.strip()

            # 2. Move all specified fields into the metadata dictionary
            for field in CONFIG_FIELDS_TO_EXTRACT:
                # Use .pop() to move the value and remove the key from temp_config_data
                if field in temp_configuration:
                    metadata_to_store[field] = temp_configuration.pop(field)
                    if field == "finishLine" and metadata_to_store["finishLine"] == None:
                        metadata_to_store["finishLine"] = []

                # Handle 'name' separately since it was popped first
                elif field == 'name':
                    metadata_to_store['name'] = config_name
            
            # Final config object creation
            default_config = {
                'id': new_config_uuid,
                'trackId': new_track_uuid,
                'name': config_name,
            }
            default_config = metadata_to_store | default_config
            new_configs.append(default_config)


    # 3. Process Outlines
    # print("Processing Outlines and updating foreign keys...")
    # new_outlines = []
    
    # for outline in outlines:
    #     old_outline_id = str(outline.get('id'))
    #     old_track_id = str(outline.get('trackId'))
        
    #     if not old_outline_id or not old_track_id:
    #         print(f"Warning: Skipping outline due to missing ID field: {outline}")
    #         continue
            
    #     # Generate UUID for the Outline entity
    #     new_outline_uuid = str(uuid.uuid4())
        
    #     # Look up the new config UUID using the old track ID
    #     new_config_uuid = config_id_map.get(old_track_id)

    #     if not new_config_uuid:
    #         print(f"Error: Missing config mapping for old track ID {old_track_id}. Skipping outline {old_outline_id}.")
    #         continue

    #     # Create a new Outline object with updated keys
    #     new_outline = outline.copy()
    #     new_outline['id'] = new_outline_uuid
    #     # Replace the old 'trackId' foreign key with the new 'config_id' foreign key
    #     new_outline['config_id'] = new_config_uuid 
    #     del new_outline['trackId'] # Remove the old, now incorrect, foreign key name
        
    #     new_outlines.append(new_outline)

    # 4. Save to new JSON files
    print("\nSaving migrated data...")
    with open(TRACKS_OUTPUT_FILE, 'w') as f:
        json.dump(new_tracks, f)
        
    with open(CONFIGS_OUTPUT_FILE, 'w') as f:
        json.dump(new_configs, f)
        
    # with open(OUTLINES_OUTPUT_FILE, 'w') as f:
    #     # Wrap outlines in the original 'outlines' key structure if it was present
    #     if isinstance(outlines_data, dict) and 'outlines' in outlines_data:
    #          json.dump({'outlines': new_outlines}, f)
    #     else:
    #         json.dump(new_outlines, f)


    # 5. Print Summary
    print("-" * 50)
    print(f"SUCCESS! Migration complete for {len(new_tracks)} tracks.")
    print(f"Generated {len(new_configs)} default configurations.")
    # print(f"Migrated {len(new_outlines)} outlines.")
    print("-" * 50)
    print(f"New Track data saved to: {TRACKS_OUTPUT_FILE}")
    print(f"New Configuration data saved to: {CONFIGS_OUTPUT_FILE}")
    # print(f"New Outline data saved to: {OUTLINES_OUTPUT_FILE}")
    # print("-" * 50)
    # print("TRACK ID MAPPING (Old Track ID -> New Track UUID):")
    # for old_id, new_id in track_id_map.items():
        # print(f"  {old_id} -> {new_id}")
    # print("-" * 50)
    # print("CONFIG ID MAPPING (Old Track ID -> New Config UUID):")
    # for old_id, new_id in config_id_map.items():
        # print(f"  Track {old_id} Config ID -> {new_id}")
    print("-" * 50)

if __name__ == '__main__':
    migrate_data()
