-- migrate:up

-- Enable trigram extension for efficient name search.
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Decompose JSONB bounds/center into typed float8 columns.
-- Bounds format: [north_lat, east_lng, south_lat, west_lng] (NE/SW corners).
-- Flat columns allow range queries for viewport-based track lookup.
ALTER TABLE tracks
  DROP COLUMN IF EXISTS bounds,
  DROP COLUMN IF EXISTS center,
  ADD COLUMN bounds_north FLOAT8,
  ADD COLUMN bounds_east  FLOAT8,
  ADD COLUMN bounds_south FLOAT8,
  ADD COLUMN bounds_west  FLOAT8,
  ADD COLUMN center_lat   FLOAT8,
  ADD COLUMN center_lng   FLOAT8,
  ADD COLUMN user_id      UUID REFERENCES users(id) ON DELETE SET NULL;

-- Track config ownership for user-created configs.
ALTER TABLE track_configs
  ADD COLUMN created_by UUID REFERENCES users(id) ON DELETE SET NULL;

-- Viewport query: find tracks whose bounding box overlaps a given viewport.
CREATE INDEX idx_tracks_bounds_north ON tracks (bounds_north);
CREATE INDEX idx_tracks_bounds_south ON tracks (bounds_south);
CREATE INDEX idx_tracks_bounds_east  ON tracks (bounds_east);
CREATE INDEX idx_tracks_bounds_west  ON tracks (bounds_west);

-- Name search with trigram index for partial/fuzzy matching.
CREATE INDEX idx_tracks_name_trgm ON tracks USING GIN (name gin_trgm_ops);

-- Common filter columns.
CREATE INDEX idx_tracks_country  ON tracks (country);
CREATE INDEX idx_tracks_official ON tracks (official);
CREATE INDEX idx_tracks_user_id  ON tracks (user_id);

-- migrate:down

DROP INDEX IF EXISTS idx_tracks_user_id;
DROP INDEX IF EXISTS idx_tracks_official;
DROP INDEX IF EXISTS idx_tracks_country;
DROP INDEX IF EXISTS idx_tracks_name_trgm;
DROP INDEX IF EXISTS idx_tracks_bounds_west;
DROP INDEX IF EXISTS idx_tracks_bounds_east;
DROP INDEX IF EXISTS idx_tracks_bounds_south;
DROP INDEX IF EXISTS idx_tracks_bounds_north;

ALTER TABLE track_configs DROP COLUMN IF EXISTS created_by;

ALTER TABLE tracks
  DROP COLUMN IF EXISTS user_id,
  DROP COLUMN IF EXISTS center_lng,
  DROP COLUMN IF EXISTS center_lat,
  DROP COLUMN IF EXISTS bounds_west,
  DROP COLUMN IF EXISTS bounds_south,
  DROP COLUMN IF EXISTS bounds_east,
  DROP COLUMN IF EXISTS bounds_north,
  ADD COLUMN center JSONB,
  ADD COLUMN bounds JSONB;
