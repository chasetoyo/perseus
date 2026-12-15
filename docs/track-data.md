# Track catalog: state, provenance, and where more data comes from

## What the seed actually contains

Measured from `internal/db/migrations/20260402000002_seed_tracks.sql` —
**295 tracks, 701 configs, all United States.**

| Field | Present | |
|---|---|---|
| `start_line` | 701 / 701 | 100% |
| `split_lines` | 688 | 98% — mostly 2 lines, i.e. 3 sectors |
| `corners` | 666 | 95% — typically 10–15 apexes |
| `sample_driving_line` | 350 | **49%** |
| `length_m` | 134 | **19%** |
| `finish_line` | 4 | 0% |

Configs are not broadly missing, and neither are split lines or corners. The
gaps are the driving line on half of them, length on four fifths, and every
track outside the US.

`finish_line` being empty is presumably deliberate — on a closed circuit the
finish *is* the start. Worth confirming for the `hill_climb` and
`hill_climb_without_start` layouts, which genuinely need a separate one.

`20260418000000_delete_bad_tracks.sql` did less than it appears to: its second
`DELETE` compares `jsonb_array_length(corners) < 5`, which is NULL rather than
true when `corners` is NULL, so the worst rows — no corners at all — were the
exact ones it skipped. `20260802000003_retire_geometryless_configs.sql`
finishes the job for the 26 it missed, on 20 tracks with no other live config.

It **soft-deletes**. All 26 carry a start line and two split lines: they are
timeable, three-sector layouts that simply cannot be drawn, and a derivation
job reading uploaded telemetry can supply precisely what they lack. The list
endpoint already hides `deleted = true`, so the visible result matches a hard
DELETE while the rows stay recoverable. The migration's own comment carries the
one-line recovery SQL, and `scripts/catalog_health.sql` lists what each retired
row is still missing.

## Why `length_m` is not derived from `sample_driving_line`

It was the obvious backfill and it does not survive checking.

The seeded driving lines average ~25 points for a ~2.8km circuit — roughly
110m between points — so summing the chords cuts the inside of every corner.
Validated against the 24 single-config tracks that have both a driving line
and a stated track length:

* median **−4.8%**, mean −6.0%
* worst: Blackhawk Farms, 23 points, **2660m derived against 3140m stated
  (−15.3%)**
* best agreement comes from the denser lines (34–38 points, within ~2%)

A length that wrong, served as fact, is worse than the NULL it replaced. So
`20260802000002_backfill_config_length.sql` copies the track's stated length
onto its config **only where exactly one live config exists**, which is
unambiguous — 54 configs. The rest stay NULL until telemetry can measure them.

The broader lesson: these lines are good enough to *draw* a track map, and not
good enough to *measure* one. Anything that needs real distance should use
uploaded session samples, which arrive at 10Hz rather than every 110m.

## Provenance

`20260802000001_track_geometry_provenance.sql` adds to `track_configs`:

* `geometry_source` — `seed` | `osm` | `derived` | `user`, NOT NULL
* `geometry_verified_at`, `geometry_verified_by`

Everything that existed became `seed`. New rows default to `user`.

**`geometry_source` is server-assigned and never read from a request body.** A
client that could label its own submission `seed` or `derived` would make the
column useless for deciding what an importer or a job may overwrite, which is
the only reason it exists. `CreateConfig` writes `user` unconditionally, and
any update touching a geometry field resets the source to `user` and clears
the verification — the tick was for the old lines, not the new ones.

## Measuring before and after

`scripts/catalog_health.sql` is read-only and safe against production:

```sh
psql "$DATABASE_URL" -f scripts/catalog_health.sql
```

It reports field coverage on live configs, a provenance breakdown, what each
retired config is missing, the point-density distribution of the driving lines
(anything under ~40 points on a full circuit is a drawing, not a survey), and
how many configs a derivation job would be allowed to touch. Run it either side
of any import or cleanup — the derived lengths looked fine until they were
measured.

## Where more data can come from

**OpenStreetMap** is the only comprehensive free source of circuit geometry —
`highway=raceway` covers most permanent circuits worldwide, including club
tracks. A bulk import should read a Geofabrik extract offline rather than hit
Overpass. It yields centreline, name, and computable length and bounds.

The blocker is licensing, not engineering: OSM is **ODbL**. Attribution is
easy; the share-alike obligation on a *derived database* is not, and a
commercial track table built from OSM plausibly is one. The "Produced Work"
carve-out is what this usually turns on, and whether track geometry qualifies
is a question for a lawyer. **Resolve it before building the importer.**

**Wikidata** is CC0 with no obligations — coordinates, length, country, and
often a link to the OSM object. Good for metadata and for discovering tracks
that are missing entirely; not detailed enough for geometry.

**Community lap-timer databases** (RaceChrono, TrackAddict, Harry's LapTimer)
hold exactly what is wanted, sectors included, because drivers contributed it.
Their terms generally do not permit bulk redistribution. Read them directly
rather than assuming; do not scrape.

**Uploaded telemetry is the best source available and the only one a
competitor cannot copy.** Every session's samples are already stored. Given a
handful of sessions on a config, the following are computable and more
accurate than anything above:

* length — median lap distance
* driving line — the median of many laps, which is the *racing* line rather
  than the centreline
* corners — curvature peaks of that line
* start/finish — where laps actually triggered

That job is `cmd/derive-geometry`, and it writes with
`geometry_source = 'derived'`.

## The derivation job

```sh
go run ./cmd/derive-geometry --dry-run     # report only
go run ./cmd/derive-geometry --apply       # write
go run ./cmd/derive-geometry --config <id> # one layout
```

A command, not a background task: it rewrites curated data, so somebody should
choose when it runs and read what it did.

For each candidate it loads up to 100 completed racing laps (GPS fixes only,
accuracy ≤ 15m), resamples each to 200 points **spaced by distance**, and takes
the component-wise **median** across laps. Distance rather than sample index
because laps are recorded at a fixed rate, so a slow corner carries far more
samples than a fast straight and index-wise averaging would weight the corner
as most of the lap. Median rather than mean because one lap with an off or a
burst of drift moves a mean and cannot move a median.

It refuses more often than it writes, and that is correct:

* fewer than 5 usable laps → nothing
* lap distances disagreeing by more than 5% (CV) → nothing, since the set is
  not one layout
* a lap with no distance at all → dropped, the rest still count

**Length is measured along the median line, not by taking the median of raw lap
distances.** That distinction is worth several percent and was only caught by
running the job end to end. Summing a raw lap inflates it: GPS scatter is
independent per sample, samples sit ~3m apart at racing speed, and every wobble
adds distance the car never travelled. On eight laps of a 1302.65m synthetic
oval with ±3m of noise, the median of raw lap distances came out **1403m
(+7.7%)** — worse than the sparse-polyline error this whole exercise exists to
avoid. Measured along the median line the same laps give **1306.9m (+0.33%)**.

Each lap is **smoothed over a ±6m window before resampling**, and that step is
load-bearing. Per-sample scatter inflates a lap's cumulative distance, and
telemetry is sampled by *time*, so a slow corner accumulates that inflation
faster per metre than a fast straight — "60% around the lap" then lands in a
different physical place on each lap, and the median across them smears into
wiggles the corner detector reads as apexes. On seeded 10Hz laps of a 1303m
oval: **1324m and five corners without it, 1303m and two with**. The synthetic
unit tests never caught this because they were spaced evenly by distance; only
time-sampled data exposes it.

Corners come from signed curvature on a ~25m stencil. A corner is a *run* of
sustained curvature, not a spike: a constant-radius arc has no single tightest
point, so peak-picking splits one 80m-radius semicircle into several false
apexes. The line is cut into stretches above the threshold with a constant hand
of turn — a change of hand ends one corner and starts the next, which is what
an esse is — and each stretch yields one apex.

Writes are guarded twice. `COALESCE` fills only the columns that are NULL, so a
config that already has a good driving line keeps it; and the `WHERE` clause
repeats the eligibility check, so a row edited or verified between listing and
writing is skipped rather than raced over. Both were verified against a real
database: a `user` row and a verified row each took **0 updates**.

## Making test data

`cmd/seed-telemetry` uploads synthetic sessions through the same public
endpoint the app uses, signing in with an email and password via Firebase — no
database access and no special privileges, so what it writes is reachable by
every code path a real upload is.

```sh
export FIREBASE_API_KEY=…   # the Firebase *Web* API key
go run ./cmd/seed-telemetry --api https://perseus.dev.example.com \
  --email me@example.com --password '…' --dry-run
```

It picks a real config (driving line, else corners, else a synthetic oval on
the track's centre), drives it lap after lap **stepping by time rather than by
path point** so corners come out denser in samples exactly as a real recorder
produces them, and posts in chunks under one upload ID so a retry is safe.
Laps vary by a few percent, the out-lap is slower, and engine channels land
sparsely the way the recorder writes them.

Its test derives geometry back out of what it generated and checks the answer
against the shape it started from — which is how the smoothing bug above was
found.

**Everything it writes is fake, and nothing downstream can tell.** Point it at
a development instance.

## What `split_lines` really is

Not a fact, and not sourceable. There is no canonical answer to "where does
sector 2 begin" at a club track, and at professional circuits the splits are
series-specific. Treat it as a product decision — an even distance division by
default, corrected by drivers — rather than something to look up.

## Who may edit a track or layout

A track or layout can be edited only while it is **driver-created** and has
**no sessions** timed on it. Everything else is locked, and the API answers
`409 {"error":"locked"}`.

- **Driver-created** means `tracks.user_id` / `track_configs.created_by` is set.
  A seeded row is nobody's and is never editable by a driver. Admins are exempt
  from this half only, so the catalog can still be corrected while nobody has
  driven it.
- **No sessions** means no non-deleted `sessions` row references the layout (for
  a track: any of its layouts, deleted ones included). This half binds admins
  too: a layout's timing lines are what its laps were measured against, so
  moving them would silently change what every lap time on it means. To change
  a locked layout, create a new one.
- **Exempt:** a layout update that carries only `sample_driving_line` and/or
  `deleted`. The app backfills the driving line from the first lap *after* the
  session that locked the layout uploads, and deleting is governed by
  authorization alone.
- Every layout read reports the lock as `has_sessions`. A session being created
  or deleted bumps its track's `updated_at`, so `updated_after` sync picks the
  change up.
- The check runs just before the write, not in the same statement. A session
  that lands in between can let one last edit through. That window is
  milliseconds, and the app only offers editing on a layout it already sees as
  unlocked.
