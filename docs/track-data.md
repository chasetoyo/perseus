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
gaps are the driving line on half of them, length on four fifths (since filled, see below), and every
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

## Where `length_m` comes from

Length belongs to the layout: `track_configs.length_m`, which is what the app shows.
`tracks.length_m` is one published figure for the venue, and says nothing about its
other layouts.

Migration `20261230000002` gave every live layout with a driving line a length: 196
had none. They are measured along the line **following its curve handles**, which is
what `service.LapLine` does. An earlier attempt joined the points with straight
chords, came out a median 4.8% short, and was rightly dropped. Following the curves,
the 162 layouts that already had a length come out a median 1.0% short, and 118 of
them are within 3%. The rest of the gap is mostly that a lap cuts inside the centre
of the road.

The lines were checked by drawing them over USGS aerial photos. They sit on the
tarmac, so where a stated length was more than 5% away, the stated one was wrong and
the measured one replaced it (27 layouts: Blackhawk 3140m to 2728m, Thunderhill West
4828m to 2655m, and so on).

* The main layout, and its mirror, take the track's published length when it is
  within 3% of the line, unless that would rank it wrongly against its siblings.
* Not replaced: Charlotte's quarter mile oval (ovals are quoted by convention),
  and Texas World (see below).
* Carolina West takes the 0.987 mi (1588m) its own site gives; the seed said 1700m.
  Half its corners are off its line, so the corners still need fixing.
* G2 Motorsports Park is not visible in the photos, so its three are unchecked.
* Compared with public records (Wikipedia, Wikidata, track sites, December 2026), 45
  of the filled lengths have a public figure: 39 are within 5%, 28 within 3%. The six
  that are not: Nashville road course and oval, Iowa, Buttonwillow Race 13, Monticello
  Full and G2 Long.
* Published figures are often rounded up. Lap-timing sites list Blackhawk at 1.71 mi,
  Thunderhill West at 1.65 and Grattan at 1.81, as measured here, against 1.95, 2.0
  and 2.0 published. Measured lengths that no public source backs: Nelson Ledges,
  Jennings, Hastings, Canaan, Inde 1, Sebring School, VIR Patriot and Grand East.
* Spring Mountain "SM Long 5km" draws an 8.3km lap, about 5 **miles**. The length is
  now 8316m; the name is probably a typo and is unchanged.

## Layouts traced from aerial photos

A layout with no `sample_driving_line` is drawn by joining its corner apexes with
straight chords, which looks like a run of sharp angles. Migration
`20261230000002` gives 41 of them a real line, traced over the USGS National Map
imagery (`basemap.nationalmap.gov`, `USGSImageryOnly`, and the newer
`imagery.nationalmap.gov` NAIP photos). US government imagery is public domain, so
it carries none of the ODbL question that blocks OpenStreetMap.

| Track | Traced | Stated | |
|---|---|---|---|
| Palmer (both ways) | 3690m | 3680m | +0.3% |
| Musselman (both ways) | 1268m | 1279m | −0.9% |
| Miami | 5385m | 5412m | −0.5%, stated kept |
| Roebling Road | 3209m | 3250m | −1.3%, stated kept |
| Pueblo | 3477m | 3540m | −1.8%, stated kept |
| Inde South (both ways) | 2358m | 2400m | −1.8%, stated kept |
| Texas World (8 layouts) | 1699–5090m | 1600–4960m | −2.4% to +3.0%, 1 Mile +6.2%, stated kept |
| Apple Valley | 1184m | 1250m | −5.3%, replaced |
| Club Motorsports | 3655m | 4000m | −8.6%, replaced |
| La Junta | 2038m | 2411m | −15.5%, replaced |
| Inde North (both ways) | 1254m | 1900m | −34%, replaced |
| The Balcony | 400m | 120m | replaced |
| Inde 3, 4 and 5 | 3568–3579m | none | |
| Lake Garnett | 4209m | none | |
| Podium Club | 3597m | none | |
| The Motor Enclave | 2795m | none | |
| Firebird East / West | 1987m / 1799m | none | |
| Bondurant-Radford | 1671m | none | |
| USA International (both ways) | 1651m | none | |
| Evergreen, `Default` / `long` | 625m / 1508m | none | |
| SpeedsportZ | 1214m | none | |
| RC1 Homestead | 288m | none | |

The lines follow the middle of the tarmac, not a racing line, and the lengths are
flat: no elevation. Expect about 2% either way. Their `geometry_source` stays `seed`.

Three are less certain. Texas World is partly demolished, with houses over turns 4
to 6, so that stretch is interpolated between the corners. The Motor Enclave was
photographed while it was being built. Firebird East is faint in the photo.

The same migration moves one apex at Apple Valley off a parallel piece of track, and
puts the corners of Inde 3, 5 and South in lap order (the first was stored last).

Two tracks could not be traced, because the photos do not show which way the lap
goes: Argyll MX, and Caffeine and Octane's Lanier. Migration `20261230000002`
soft-deletes both.

When tracing more, request the image in Web Mercator (`bboxSR=3857`). The server
keeps pixels square in the requested projection, so asking in degrees stretches the
picture north to south (about 20% at 35°N) and every length comes out wrong. Corner
apexes that drift off the tarmac towards the top and bottom are the sign of it.

## Direction (`direction`)

`track_configs.direction` is `cw`, `ccw` or null, and it is **generated by the
database** from the order of `corners` (`track_corners_direction()`): the signed
area of the polygon the corners trace, on a flat local projection. It is not
writable and cannot drift, so it is right for seeded, user-made and edited layouts
alike. A user-made layout without corners takes it from the outline its editor saved in
lap order. Null means neither says: unknown, never a default.

Do not derive it from `sample_driving_line`. The point order of that spline does
**not** follow the lap: against the 26 seeded layouts whose name states a direction
it agreed 14 times (chance), and an "X" and its "X reverse" share an orientation.
Corner order matched all 26 of those, and 38 of the 40 that have corners at all;
the two misses were Racing Xperience's CW and CCW layouts, which were labelled the
wrong way round and are renamed by migration `20261217000001`. All 8 seeded
"X" / "X reverse" pairs come out opposite, and a repository test keeps both facts
true. A recorded lap's GPS path is still the authority for what was actually
driven; this is the best guess for a layout nobody has driven.

## Syncing a client's copy

`GET /api/v1/tracks?updated_after=` only adds or changes tracks: a deleted one,
or one the filters now leave out, just stops being listed. So every page also
carries `catalog_count`, the size of the whole filtered catalog. A client that
holds a different number asks `GET /api/v1/tracks/ids` with the same filters and
drops what is not in it. The list, the count and the ids share one predicate,
`trackListWhere`; keep it that way.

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
