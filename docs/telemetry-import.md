# Importing telemetry files

`POST /api/v1/sessions/import` turns a telemetry file into a session in the driver's
history. It reads RaceRender-format CSV (TrackAddict, RaceBox, Harry's LapTimer
and others export it) and Racelogic VBO (VBOX, RaceBox, Porsche Track Precision
and others), told apart by content rather than by file name. The companion app uploads the file; the server does everything else.

```
file ─► parseRecording  ─► AnalyseCircuit ─► resolveTrack ─► Backfill (chunked)
         columns, units,      complete laps,    match / add a     5,000 samples a
         timing points        lap length        layout / new      request, one
                                                track             upload_id
```

## Request

`multipart/form-data` with the file in a part named `file`, or the raw file as the
body. Options are query parameters or, in multipart, text parts
placed *before* the file (the body is streamed, not buffered):

| Option | Meaning |
|---|---|
| `session_type` | `circuit` (default), `hill_climb`, `free_drive`, `drag`. Only circuit sessions are matched to a track. |
| `track_config_id` | File under this layout; skips detection. |
| `vehicle_id` | Omit for the default vehicle, `null` for none. |
| `track_name`, `layout_name` | Names for a track or layout the import creates. |
| `filename` | The file's name when it is the raw body; it can carry the date. Query only. |
| `dry_run` | Parse and match, write nothing, report the decision and whether the file was imported before. |

Body limit is 64 MiB and 300,000 rows (about eight hours at 10 Hz).

## Hostile files

An upload is read as text, line by line, and never written to disk, unpacked or
run.

- Archives and other binary files are refused from their first bytes. Nothing
  decompresses a body, `Content-Encoding` included, so there is no zip bomb.
- A small file can still decode to a large one, so besides the body and row limits
  a file may hold 2,000,000 engine readings and 2,000 laps. At those limits it
  takes about 200 MB to read, and two imports run at a time, one per driver. An
  import that waits 15 s for a place gets a 429.
- Names taken from a file or form have control characters and broken UTF-8
  removed, which Postgres would refuse.
- Every value reaches SQL as a bound parameter.

## What the CSV parser accepts

Columns are found by name, so files from different apps work. Required: `Time`,
`Latitude`, `Longitude`. Everything else is optional: `UTC Time`, `Lap`,
`GPS_Update`, `GPS_Delay`, `Accuracy (m)`, `Altitude (m|ft)`, `Speed (MPH|Km/h|m/s|kts)`,
`Heading`, `Accel X/Y/Z` (or `X/Y/Z`), `OBD_Update` and any `... *OBD` column.

- Speed is converted to mph from the unit in the column name.
- Wall-clock time is anchored once from the first valid `UTC Time` and every
  sample is placed at anchor + elapsed, so one stale UTC cell cannot move a
  sample. With no UTC the start comes from a `Log-yyyymmdd-hhmmss` file name,
  then from upload time; both add a warning.
- Rows with no valid position or time are skipped and counted, never fatal.
- OBD channels are kept only on rows flagged `OBD_Update`, as the live recorder
  does; the repeated rows between them are about nine tenths of the file.
- `# End Point`, `# Split Point N` and `# Start Point` comment lines are the
  logger's timing points. `@ -1.00 deg` means no heading was recorded.

## What the VBO parser accepts

`internal/importer/vbo` gives the same `Recording`. Required columns: `time`,
`lat`, `long`, `velocity`. Writers stray from the format, so it also:

- reads positions as minutes with longitude positive west, and takes the start
  line's latitude and longitude in whichever order puts it on the track,
- converts speeds logged in m/s under a km/h header (the path covers more than
  twice the ground the speed allows), and derives a heading that never changes,
- numbers the laps itself, one per pass of the `[laptiming]` start line,
- dates the rows, which carry only a time of day, from an ISO date in the file
  name, then from the `File created` line, moved a day when UTC and local time
  fall either side of midnight,
- keeps engine speed, throttle, brake, steering, gear and oil and coolant
  temperature, and drops the logger's own channels.

Check it against real recordings with
`VBO_SAMPLES=dir go test ./internal/importer/vbo -run RealFiles -v`.

## Which track a session belongs to

A file carries no track identity, so a layout is recognised by agreement of
four signals (`internal/service/track_matcher.go`):

1. the logger's finish point lies within 75 m of the layout's start line,
2. at least half the layout's split lines are crossed by a typical lap,
3. the median lap is within 10 % of the layout's `length_m` (when it has one), and
4. a typical lap meets the layout's corners in order, not in reverse (when it
   has at least three).

The length check separates sibling layouts that share a gate: on the seeded
High Plains Raceway the Full, West, North and Short layouts all start at the
same line. The corner order separates a layout from the same one driven the
other way; if only the other direction exists, the import adds a private layout
to that track. Only complete laps count; out-laps, in-laps and a lap cut off by the
end of the file are dropped by length.

| Outcome | When | Effect |
|---|---|---|
| `provided` | `track_config_id` given | nothing inferred |
| `matched` | a visible layout fits | session filed under it |
| `new_layout` | a known track, but no layout fits | private layout added to that track |
| `new_track` | nothing in the catalog is nearby | private track and layout created from the laps |
| `none` | not a circuit session, or no complete lap | session stored without a layout |

Created tracks and layouts are **always private** to the importing driver: the
import calls `TrackService` with `isAdmin=false`, so it can never publish an
official track. The new layout gets timing lines drawn across the track at the
logger's points (perpendicular to travel, 24 m wide), a 200-point driving line,
corners and a measured length, from the median of the laps when there are at
least five and from one representative lap otherwise (reported as a warning).
A later file from the same place matches the layout the first one created, so
repeat imports do not multiply tracks.

## Lap times

The file only numbers its laps. When the session is scored, each lap is timed from
one crossing of the layout's start line to the next, placed between the two samples
either side of it (`internal/service/imported_laps.go`). Until then the lap shows
its first sample to its last, which is up to a sample short at each end.

If the GPS was lost for more than 2.5 s as the car crossed the line, the laps before
and after it are marked `invalid`: their times are a guess, and a guess that is too
short would become the best lap.

## Idempotence

The upload id is `racerender:` plus the first 40 hex characters of the file's
SHA-256. Importing the same bytes again returns the first session with
`already_imported: true`. An import interrupted part-way is resumed by running
it again: chunks already stored are skipped.

## Exercising it

```
firebase/functions/venv/bin/python scripts/import_racerender.py FILE... \
    --email you@example.com --dry-run        # IMPORT_PASSWORD from the environment
```

(`requests` is installed in that venv.) Drop `--dry-run` to import.

## Not done

- Files with no `Lap` column land on lap 0; laps are not re-detected from the
  finish line.
- Layouts that sessions already use are locked, so a file that matches a
  layout poorly creates a new one rather than adjusting the old.
- Other formats (NMEA, MoTeC, AiM) would each be another parser producing the same `Recording`.
