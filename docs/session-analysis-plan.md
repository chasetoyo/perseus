# Session Analysis Rebuild

What Perseus needs to move from a session scorecard to real time-loss attribution — the class
of analysis Garmin Catalyst and Porsche Track Precision are built on — plus a ground-up
replacement for the four session scores, which are currently measuring the wrong things.

| | |
|---|---|
| **Branch** | `update-sessions` |
| **Scope** | circuit + free drive |
| **Excluded** | track leaderboards; hill-climb / drag-specific analysis |
| **Progress** | Phases 0–2 ✅ shipped · Phases 3–5 not started |

---

## Contents

1. [Where we actually are](#1-where-we-actually-are)
2. [Scoring, rebuilt](#2-scoring-rebuilt)
3. [The two foundations](#3-the-two-foundations)
4. [Feature specs](#4-feature-specs)
5. [Build sequence](#5-build-sequence)
6. [Risks & open calls](#6-risks--open-calls)

---

## 1. Where we actually are

`session_summaries` holds best lap, average lap, top speed, top G, and four 0–10 scores. That
is a *scorecard*: it tells a driver how the session went in aggregate. It never tells them what
to do differently on the next run.

Catalyst and Porsche Track Precision are not scorecards. Both are built on one primitive:
**time-loss attribution** — splitting the lap into segments, finding your best in each, and
ranking where the remaining time is. "Turn 5, −0.42s, your biggest opportunity" is a sentence
Perseus cannot currently produce, and it is the entire reason those products exist.

The good news is that the ingredients are already in the database. `track_configs` carries
`split_lines`, `corners`, and `sample_driving_line`. `telemetry_samples` carries position,
speed, and three-axis acceleration at roughly 10 Hz. Nothing in the analysis layer reads any of
it — `summary_computer.go` looks only at lap durations and raw sample extremes.

### What is broken today

Four concrete defects in `internal/service/summary_computer.go`, all of which corrupt the
numbers we already show users. **All four are fixed as of Phase 0** — see
[the Phase 0 record](#phase-0--stop-showing-wrong-numbers-shipped) for what each became.

| Defect | Where | Effect |
|---|---|---|
| Fixed 85 mph reference | `scorePerformance` | Average speed ÷ 85. A flawless kart session scores near zero; a mediocre Road America session scores 10. The number is a proxy for track length, not driving. |
| Sample-rate dependence | `scoreHandling` | Sums `\|Δaccel_y\|` between consecutive samples with no division by `Δt`. A 20 Hz device scores worse than a 10 Hz device for identical driving. It also penalises building lateral load quickly, which is what fast drivers do. |
| Unfiltered lap set | `scoreConsistency` | Every lap with a `duration_ms` counts. One out-lap, one traffic lap, or one cool-down destroys the coefficient of variation, so the score mostly measures whether the driver remembered to stop the timer. |
| Fabricated defaults | all three | Every score returns `5.0` when it has insufficient data. A free-drive session with no laps at all produces a confident-looking 5.0 / 5.0 / 5.0 that means nothing. We are inventing data and rendering it identically to real data. |

> **The one that matters most.** The fabricated `5.0` is the worst of the four, because it is
> indistinguishable from a real result at the API boundary. Everything below assumes the new
> rule: **a score we cannot compute is `null` with a stated reason**, never a middle value.

---

## 2. Scoring, rebuilt

Three principles drive the replacement, and each one falls directly out of a defect above.

1. **Score against the driver, not against a constant.** There is no universal reference speed.
   The only fair benchmarks are the driver's own history at this track configuration and the
   driver's own theoretical best within the session. Both are free, both are track- and
   car-agnostic, and both work from the very first session.
2. **Every metric must be invariant to sample rate, track length, and vehicle.** If a score
   moves when the driver switches phones, it is not measuring driving.
3. **Confidence is a first-class output.** Two clean laps cannot support a 9.4. Report how much
   the result should be trusted alongside the result.

The **0–10 scale with one decimal is retained** — it carries the same resolution as 0–100 and
avoids a breaking response change.

### The four sub-scores

| Score | Weight | Status | Measures |
|---|---|---|---|
| **Pace** | 0.35 | replaces Performance | How fast, against your own benchmark at this configuration rather than an absolute speed. |
| **Consistency** | 0.30 | rebuilt inputs | How repeatable, over clean laps only, using a spread statistic that survives one bad lap. |
| **Control** | 0.20 | replaces Handling | How much of the available grip is used, and how smoothly — normalised by time and by peak grip. |
| **Improvement** | 0.15 | new | Did you get faster across the session. The one score a slow beginner can max out. |

#### Pace

Resolve a reference lap time `T_ref` by walking a ladder until one hits, then compare the
session's best clean lap to it. The `tanh` shape means outliers saturate smoothly instead of
clipping at the boundary, so a wildly off benchmark cannot produce a hard 0 or 10.

```
# reference ladder, first match wins
1. your best clean lap at this track_config in this vehicle (prior sessions)
2. your best clean lap at this track_config in any vehicle,
   scaled by power-to-weight ratio from vehicles.horsepower / weight_lbs
3. null -> Pace is null, Overall re-weights without it

# score
ratio = T_ref / T_best_clean          # ratio > 1 means faster than benchmark
pace  = 5 + 5 * tanh( (ratio - 1) / 0.04 )

# matching your benchmark = 5.0; ~4% faster ~= 8.8; ~4% slower ~= 1.2
```

Storing `pace_reference_ms` and `pace_reference_source` on the summary matters: the app can
then say *"2.1s off your Laguna PB in the Miata"* rather than showing a bare 6.2.

#### Consistency

Median absolute deviation instead of standard deviation, so a single surviving outlier moves
the result far less. The halving curve reflects how lap-time spread actually distributes: the
gap between 0.6% and 1.2% is meaningful to a driver, the gap between 4% and 6% is not.

```
# clean laps only, n >= 3 or null
m    = median(t)
rMAD = 1.4826 * median(|t_i - m|) / m
consistency = 10 * 0.5 ^ (rMAD / 0.012)

# rMAD 0.0% -> 10.0   0.6% -> 7.1   1.2% -> 5.0   2.4% -> 2.5
```

The session-level number is the headline. The *useful* output is per-segment consistency, which
names the corner you cannot repeat — that arrives with [F3](#f3--segment-timing--time-loss-ranking).

#### Control

Two components, both dimensionless. Grip utilisation asks whether the friction circle is being
filled or only its axes; smoothness asks how abruptly load is applied, in G per second so the
sample rate cancels.

```
# A. grip utilisation -- is the g-g plot round or X-shaped?
bin (a_long, a_lat) into 16 angular sectors
e_k       = p95(|a|) within sector k
roundness = p20(e_k) / p90(e_k)      # 1.0 = perfectly round envelope

# B. smoothness -- jerk, normalised by time and by peak grip
j_i    = |a_i - a_(i-1)| / (t_i - t_(i-1))     # G/s -- fixes the rate bug
g_max  = p95(|a|)
jn     = p90(j) / g_max
smooth = 10 * clamp( 1 - (jn - 1.5) / 4.5, 0, 1 )

control = 0.60 * (10 * roundness) + 0.40 * smooth
```

> **Hard prerequisite.** Both components assume `accel_x` is longitudinal and `accel_y` is
> lateral. On a phone mounted at any angle they are mixed, and the g-g plot becomes a rotated
> blob that scores as though the driver never combines braking with turning. Control cannot ship
> before frame alignment: derive the longitudinal axis per session by rotating the accelerometer
> frame until it best correlates with `d(speed_mph)/dt` from GPS, then apply that rotation to
> every sample. Roughly a day of work, and it also improves `top_accel_g`.

#### Improvement

A Theil–Sen slope over clean lap times — robust regression, so a single traffic lap that
slipped through classification does not flip the sign.

```
# clean laps only, n >= 4 or null
slope    = TheilSen(lap_index, t)        # ms per lap, negative = improving
gain_pct = -slope * (n - 1) / median(t) * 100
improvement = 5 + 5 * tanh( gain_pct / 2.0 )

# flat session = 5.0; 2% faster across the session ~= 8.8
```

### Confidence and the null policy

Confidence is a geometric mean on 0–1, so any single bad input drags it down — which is
correct. Twenty laps of 3 Hz GPS at 40 m accuracy should not read as trustworthy just because
the lap count is high.

```
c_laps = clamp( (clean_laps - 2) / 6, 0, 1 )
c_gps  = clamp( (15 - p75(accuracy_m)) / 10, 0, 1 )
c_rate = clamp( (hz - 2) / 8, 0, 1 )
confidence = (c_laps * c_gps * c_rate) ^ (1/3)

overall = weighted mean of the non-null sub-scores, weights renormalised
        -> null entirely when confidence < 0.30
```

Renormalising rather than substituting is what makes a first-ever visit to a track work: Pace is
null, the other three carry weights 0.30 / 0.20 / 0.15 renormalised to 0.46 / 0.31 / 0.23, and
the app shows three scores instead of four rather than a wrong fourth.

#### Free drive

No laps means Pace, Consistency, and Improvement are all null and `overall` is null. Only
Control is meaningful. The free-drive summary is a different object — distance, duration, max
speed, peak G, Control — and the app should render a different card rather than a scorecard
with three blanks in it.

Hill-climb and drag sessions need no dedicated logic. They run the same path and produce
whatever their lap structure supports, with the null policy covering the rest.

### Shipping this in two stages

The full model depends on clean lap classification, which depends on segment timing. That is a
real dependency and worth being honest about — but the four defects can be fixed immediately,
without any of it.

| Stage | Contains | Depends on | Size | Status |
|---|---|---|---|---|
| **v1.5 — stop the bleeding** | Delete the 85 mph constant and the `5.0` defaults; divide jerk by `Δt`; exclude lap 0 and any unclosed final lap; return nulls with reasons; add `score_version`. | nothing | S · ~1 day | ✅ shipped |
| **v2 — the model above** | All four sub-scores, confidence, reference ladder, free-drive path. | F2, F3, F4, frame alignment | L · ~1 week | not started |

> **Calibration.** Every constant above — `0.04`, `0.012`, `1.5 / 4.5`, `2.0` — is a defensible
> starting point, not a measured one. Before v2 ships, run the scorer over the seeded telemetry
> in `scripts/seed_telemetry.py` plus whatever real sessions exist and check the distributions:
> each sub-score should spread across its range rather than clumping at 5.0 or pinning at 10.
> Put the constants in one exported `ScoringParams` struct so recalibration is a value change,
> not a code change, and so `score_version` can pin which set produced a row.
>
> The `ScoringParams` struct exists as of Phase 0, in
> `internal/service/scoring_params.go`, holding the v1.5 constants. v2 extends it rather than
> introducing a second home for tunables. The distribution check itself has **not** been run —
> it is still a Phase 3 prerequisite.

---

## 3. The two foundations

Almost every feature below reduces to a query once these two exist. Both are unglamorous and
both should be built first.

Both shipped in Phase 1 — see [the Phase 1 record](#phase-1--foundations-shipped).

### F1 — Distance along the lap ✅

One column: how many metres along the racing line each sample sits. Project each GPS point onto
`sample_driving_line` and store the arc length. Comparing two laps by *time* is meaningless once
they diverge; comparing them by *distance* is the operation every overlay feature is made of —
the delta trace, driving-line comparison, corner windows, predictive lap timing, cross-session
comparison.

`geometry_deriver.go` already has most of this: `ResampleByDistance`, `PathLengthM`, and
`HaversineM` do the arithmetic. What is needed is nearest-segment projection onto the resampled
line plus a monotonicity guard so GPS scatter cannot walk the distance backwards.

```sql
ALTER TABLE telemetry_samples ADD COLUMN distance_m double precision;

CREATE INDEX idx_samples_session_lap_dist
  ON telemetry_samples (session_id, lap_number, distance_m);
```

- **Depends on** — nothing; needs a config with `sample_driving_line`
- **New code** — `internal/service/distance_mapper.go`
- **Touches** — `geometry_deriver.go`, `telemetry_repository.go`, `summary_computer.go`
- **Note** — Add the column nullable so the migration is instant on a large table, then backfill
  per session in the summary worker. Configs without a driving line simply leave it null.
- **Size** — M · ~3 days

### F2 — Lap classification ✅ (crude version)

Label every lap so the rest of the system can ignore the ones that are not representative. This
single change is what makes Consistency, Pace, Improvement, and theoretical best trustworthy,
and none of them are worth computing without it.

The traffic rule is the interesting one, and it is why classification is *better* after segment
timing exists: a lap that is slow in one or two segments and normal everywhere else was traffic;
a lap that is slow everywhere was the driver. Ship a crude version on lap totals first, then
sharpen it once F3 lands.

```sql
ALTER TABLE laps
  ADD COLUMN quality text NOT NULL DEFAULT 'unclassified',
  ADD COLUMN quality_reason text,
  ADD CONSTRAINT laps_quality_check CHECK (quality IN (
    'unclassified','clean','out','in','traffic','incident','invalid'));
```

- **Depends on** — nothing for v1; sharpened by F3
- **New code** — `internal/service/lap_classifier.go`
- **Touches** — `telemetry_repository.go` (`ListLapsBySessionID` gains a quality filter),
  `summary_computer.go`
- **Rules** — `out`: lap 0, or a lap starting from stationary · `in`: final lap not closed by a
  finish-line crossing · `incident`: a segment >3σ slow with a speed collapse · `traffic`: total
  >1.5×IQR slow but ≤2 segments abnormal · `invalid`: GPS accuracy or coverage below threshold
- **Size** — M · ~2 days

---

## 4. Feature specs

Ordered by dependency, not by value. F3 and F4 are the ones that change what the product *is*.

### F3 — Segment timing & time-loss ranking ✅

The core feature. Split every lap at `split_lines` — or, for configs without them, at midpoints
between detected `corners` — and record a row per segment per lap. Then the headline output is a
ranked list: for each segment, your best versus your median, sorted descending by the gap.
*"Turn 5: you are 0.42s off your own best there, more than anywhere else on the lap."*

Once these rows exist, per-segment consistency, theoretical best, traffic detection, and corner
metrics are all queries against the same table.

```sql
CREATE TABLE lap_segments (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
  lap_id          uuid NOT NULL REFERENCES laps(id) ON DELETE CASCADE,
  session_id      uuid NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  segment_index   smallint NOT NULL,
  entry_offset_ms integer NOT NULL,   -- from lap start
  duration_ms     integer NOT NULL,
  entry_speed_mph double precision,
  min_speed_mph   double precision,
  exit_speed_mph  double precision,
  max_lat_g       double precision,
  max_brake_g     double precision,
  created_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (lap_id, segment_index)
);
CREATE INDEX idx_lap_segments_session ON lap_segments (session_id, segment_index);
```

- **Depends on** — F1 (much more accurate with `distance_m`)
- **New code** — `internal/service/segment_computer.go`,
  `internal/repository/segment_repository.go`
- **Model** — `model.LapSegment`, `model.SegmentOpportunity`
- **Endpoints** — `GET /sessions/:id/segments` (matrix of lap × segment) ·
  `GET /sessions/:id/opportunities` (ranked time loss)
- **Size** — L · ~4 days

### F4 — Theoretical best lap ✅

Sum of your best time in each segment. Nearly free once F3 exists, and it is the single most
motivating number the app can show: *"you have a 1:52.3 in you today — you drove 1:54.1."* Every
serious tool leads with this and Perseus currently has no equivalent.

Also feeds a second score-adjacent metric worth surfacing: **execution**, the ratio of
theoretical best to actual best, which isolates "can you string it together" from raw pace.

```sql
ALTER TABLE session_summaries
  ADD COLUMN theoretical_best_ms integer,
  ADD COLUMN clean_lap_count     integer;
```

- **Depends on** — F2, F3
- **Touches** — `summary_computer.go`, `model.SessionSummary`
- **Endpoint** — folded into the existing summary response
- **Size** — S · ~1 day

### F5 — Scoring v2

The model from section 2, wired in. Keeping the deprecated columns for one release and writing
both old and new lets the app migrate without a flag day.

```sql
ALTER TABLE session_summaries
  ADD COLUMN score_pace            double precision,
  ADD COLUMN score_control         double precision,
  ADD COLUMN score_improvement     double precision,
  ADD COLUMN score_confidence      double precision,
  ADD COLUMN score_version         smallint NOT NULL DEFAULT 1,
  ADD COLUMN pace_reference_ms     integer,
  ADD COLUMN pace_reference_source text;

-- score_handling and score_performance stay, written by the v1 path,
-- dropped one release after the app stops reading them.
```

- **Depends on** — F2, F3, F4, accelerometer frame alignment
- **New code** — `internal/service/scoring/` — one file per sub-score, plus `params.go` holding
  every constant
- **Touches** — `summary_computer.go` becomes orchestration only; `summary_computer_test.go` is
  largely rewritten
- **Testing** — Table-driven per sub-score with synthetic sessions: a perfectly consistent
  driver, a driver who improves, a session with one traffic lap, a two-lap session (expect
  nulls), a free drive (expect Control only)
- **Size** — L · ~1 week

### F6 — Corner metrics

Per corner, per lap: minimum apex speed, entry and exit speed, brake point as distance before
the apex, and time at full throttle out of it. Minimum corner speed is the most predictive single
input to lap time and the most directly coachable — *"your apex speed in T3 is 4 mph below your
best lap of the day."*

Corner windows come from `track_configs.corners` plus `distance_m`; the brake point is the first
sustained negative longitudinal G before the apex, which needs the same frame alignment Control
does.

- **Depends on** — F1, F3, frame alignment
- **Storage** — Extends `lap_segments` where segments are corner-derived; otherwise a
  `lap_corners` table with the same shape
- **Endpoint** — `GET /sessions/:id/corners`
- **Size** — M · ~3 days

### F7 — Reference lap & delta trace

Porsche Track Precision's signature view. Pick a reference lap — session best, personal best, or
an explicitly chosen one — resample both laps onto a shared distance grid, and return cumulative
time delta at each point. The driver sees continuously where they gained and lost, not just per
sector.

Almost entirely a query once F1 exists. The work is resampling and payload size: return a fixed
grid (500–1000 points) rather than raw samples so the response stays small and the client can
plot it directly.

```
GET /sessions/:id/delta?lap=7&reference=best&points=750

{ "distance_m": [0, 4.2, 8.4, ...],
  "delta_ms":   [0, -12, -31, ...],     # negative = faster than reference
  "speed_mph":  [...], "reference_speed_mph": [...],
  "path":       [[lat,lng], ...],       # for line comparison on the map
  "reference":  { "lap_id": "...", "source": "session_best", "duration_ms": 112340 } }
```

- **Depends on** — F1, F2
- **New code** — `internal/service/delta_service.go`
- **Endpoint** — `GET /sessions/:id/delta`
- **Unlocks** — Predictive lap timing in the app, from the same resampled reference evaluated
  live
- **Size** — M · ~3 days

### F8 — Personal bests & progression

Best clean lap per driver per track configuration per vehicle, maintained as sessions close.
*"1.2s faster at Laguna than in May"* is the retention feature, and it is one the OEM tools
structurally cannot match because they are single-session file browsers. It also supplies rung 1
of the Pace reference ladder, which is why it should not slip past F5.

```sql
CREATE TABLE personal_bests (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
  user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  track_config_id uuid NOT NULL REFERENCES track_configs(id),
  vehicle_id      uuid REFERENCES vehicles(id),
  lap_id          uuid NOT NULL REFERENCES laps(id) ON DELETE CASCADE,
  session_id      uuid NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  duration_ms     integer NOT NULL,
  achieved_at     timestamptz NOT NULL,
  UNIQUE (user_id, track_config_id, vehicle_id)
);
```

- **Depends on** — F2; a PB set on a traffic-shortened lap is worse than no PB
- **New code** — `internal/repository/progress_repository.go`,
  `internal/service/progress_service.go`
- **Endpoints** — `GET /me/bests` · `GET /me/progress?track_config_id=&vehicle_id=`
- **Care** — Soft-deleting a session must recompute any PB it held; recompute rather than cascade
- **Size** — M · ~3 days

### F9 — G-G diagram & track heatmap

Two visualisations off data already in the table, bundled because they share an endpoint shape.
The g-g scatter shows unused grip — the classic "you are not braking and turning at the same
time" coaching moment — and is the visual explanation of the Control score, which makes that
score legible instead of mysterious. The heatmap colours the GPS trace by speed or lateral G and
is the cheapest high-perceived-value thing on this list.

Server-side downsampling is the whole job: a 20-minute session is ~12,000 samples and the client
needs a few hundred. For the g-g plot, return the binned envelope from the Control computation
rather than raw points.

- **Depends on** — frame alignment (g-g only); F1 for distance-aligned heatmaps
- **Endpoints** — `GET /sessions/:id/analysis/gg` ·
  `GET /sessions/:id/analysis/trace?channel=speed|lat_g&points=600`
- **Size** — S · ~2 days

### F10 — OBD channels

`telemetry_samples.obd` is written on ingest and read by nothing. Extracting throttle position,
brake, RPM, gear, and coolant/oil temperature gives the app real driver-input traces to sit under
the delta graph, plus a heat-soak view over the session that track-day drivers genuinely act on.

First step is unglamorous but necessary: pin the JSON shape. Define a typed `model.OBDFrame` with
explicit nullable fields and a documented PID mapping, rather than leaving every consumer to
guess at the blob. Brake-and-throttle overlap detection then falls out as a nice smoothness
signal that does not depend on the accelerometer at all.

- **Depends on** — nothing; parallelisable throughout
- **New code** — `internal/model/obd.go`, extraction in `telemetry_service.go`
- **Open** — Whether hot channels get promoted to real columns. Recommend yes for `rpm`,
  `throttle_pct`, `brake_pct` once the shape is stable — JSONB extraction across millions of rows
  will not hold up
- **Size** — M · ~3 days

### F11 — Video sync offset

Every competitor has video overlay, and the backend's share of it is small: a per-session video
reference and a signed offset between video timestamp zero and `session.started_at`. The app does
the alignment UI and the rendering; Perseus just has to remember the number and hand back
time-aligned telemetry for a requested window.

- **Depends on** — nothing on the backend; large app-side effort
- **Schema** — `sessions.video_url text`, `sessions.video_offset_ms integer`
- **Size** — S · ~1 day backend

---

## 5. Build sequence

Six phases. The ordering resolves one real tension: scoring is the stated priority, but a
genuinely good scoring model needs clean laps, which need segments. Phase 0 honours the priority
by fixing every defect that has no dependencies, immediately, and Phase 3 delivers the real model
once its inputs exist.

### Phase 0 — Stop showing wrong numbers (shipped)

Scoring v1.5. No new tables, no new dependencies — delete the fixed reference, normalise jerk by
`Δt`, drop out-laps, replace fabricated defaults with nulls and reasons.

**Ships:** honest scores · **Size:** ~1 day · **Status:** ✅ complete

#### What each defect became

| Defect | Fix | Where |
|---|---|---|
| Fixed 85 mph reference | `scorePerformance` deleted outright. Performance is now always `null` with reason `no_reference` — there is no honest benchmark until the Pace ladder lands in F5, and a wrong number is worse than no number. | `summary_computer.go` |
| Sample-rate dependence | Each `\|Δaccel_y\|` is divided by its elapsed interval, giving mean jerk in G/s. Pairs spanning a lap boundary or a gap wider than `MaxSampleGapS` (0.5 s) are skipped — a difference across a dropout is not a rate of change. | `scoreHandling` |
| Unfiltered lap set | `scorableLaps` keeps only laps with `lap_number > 0`, a non-nil `ended_at`, and a positive duration, which drops the out-lap and any lap the driver never closed with a crossing. | `scorableLaps` |
| Fabricated defaults | Every sub-score returns `(*float64, reason)`. Nothing returns `5.0` for missing data. `score_overall` is the weighted mean of the surviving sub-scores with the null ones' weights redistributed, and is itself null when none survive. | all |

#### Schema

`20260830000001_scoring_v15.sql` adds two columns to `session_summaries`:

```sql
ALTER TABLE session_summaries
    ADD COLUMN score_version smallint NOT NULL DEFAULT 1,
    ADD COLUMN score_reasons jsonb;
```

`score_version`: `1` = legacy scorer (the backfill value for every pre-existing row), `2` = v1.5.
F5 takes the next value. `score_reasons` maps a score's JSON field name to why it is null —
`insufficient_laps`, `insufficient_samples`, `no_reference`, `no_subscores` — so the app can say
*"not enough laps"* instead of rendering a blank.

#### Deliberately deferred

- **Consistency still uses CV, not rMAD.** The spread statistic is a v2 change (§2); Phase 0 only
  fixed the input set and the null policy. It requires 2 laps and returns null below that.
- **Lap filtering is crude.** In-lap, traffic, and incident detection need per-segment times.
  F2 sharpens `scorableLaps` into a real classifier.
- **`HandlingZeroJerkGPerS = 3.0` is uncalibrated**, like every other constant. It lives in
  `ScoringParams` so recalibration is a value change.
- **No backfill of existing summaries.** Rows written by the legacy scorer keep
  `score_version = 1` and their old values. Recompute is deliberately left to the invalidation
  work named in §6 rather than bolted on here.

#### Files touched

| File | Change |
|---|---|
| `internal/db/migrations/20260830000001_scoring_v15.sql` | new — the two columns above |
| `internal/service/scoring_params.go` | new — `ScoringParams` + `DefaultScoringParams()` |
| `internal/service/summary_computer.go` | scorers return `(*float64, reason)`; `scorableLaps`, `scoreOverall`, `recordReason` added; `scorePerformance` deleted |
| `internal/model/model.go` | `ScoreVersion`, `ScoreReasons` (JSONB `Valuer`/`Scanner`), version and reason constants |
| `internal/repository/telemetry_repository.go` | both new columns read and written |
| `internal/service/summary_computer_test.go` | `5.0`-default assertions replaced with null-and-reason assertions; sample-rate-invariance and gap-skipping tests added |
| `docs/swagger.*`, `internal/db/schema.sql` | regenerated |

### Phase 1 — Foundations (shipped)

F1 distance mapping, F2 lap classification, and accelerometer frame alignment. Nothing
user-visible ships here, which is exactly why it is worth naming as its own phase rather than
letting it hide inside a feature.

**Ships:** nothing visible · **Size:** ~1 week · **Status:** ✅ complete

#### What shipped

| Piece | Where | Notes |
|---|---|---|
| **Frame alignment** | `internal/service/frame_aligner.go` | `AlignFrame` recovers the mount rotation in closed form — θ = `atan2(Σ a_y·g, Σ a_x·g)` against GPS-derived acceleration — so no search is needed. Rejected below 0.30 correlation, and a rejected fit is the identity rather than a guess. Stored on the session, not folded silently into the samples. |
| **Distance mapping** | `internal/service/distance_mapper.go` | Nearest-point projection onto the resampled driving line, with a forward-biased search window and a monotonicity guard. Configs with no line leave `distance_m` null. |
| **Lap classification** | `internal/service/lap_classifier.go` | `out` / `in` / `invalid` / `traffic` / `clean` on lap totals and telemetry quality. |
| **Pipeline** | `summary_computer.go` | `Compute` runs align → map → classify → score. Every stage degrades rather than fails. |

`scorableLaps` now means "the classifier called it clean", with a fallback to the Phase 0 rule
for unclassified laps so old sessions still produce a summary.

#### Schema

```sql
ALTER TABLE telemetry_samples ADD COLUMN distance_m double precision;
CREATE INDEX idx_samples_session_lap_dist ON telemetry_samples (session_id, lap_number, distance_m);

ALTER TABLE laps
    ADD COLUMN quality text NOT NULL DEFAULT 'unclassified',
    ADD COLUMN quality_reason text,
    ADD CONSTRAINT laps_quality_check CHECK (quality IN (
        'unclassified','clean','out','in','traffic','incident','invalid'));

ALTER TABLE sessions
    ADD COLUMN accel_rotation_rad double precision,
    ADD COLUMN accel_rotation_confidence double precision;
```

#### Compute cost — measured, not assumed

The §6 risk row asked for a benchmark before this became a production incident.
`analysis_bench_test.go` sizes to the worst case named there — a 40-minute session at 20 Hz,
48,000 samples — on an M3:

| Stage | Cost |
|---|---|
| Frame alignment | 2.6 ms |
| Distance mapping | 312 ms |
| Lap classification | 0.8 ms |
| **Full pipeline** | **~315 ms** |

Distance mapping dominates and is the only stage whose cost scales with anything but sample
count, since each sample searches a window of line points. At ~0.3 s against a 5-minute lock TTL
there is no problem to solve yet; the benchmark exists so that stops being an assumption. **The
single-pass / streaming rework in §6 is not needed at this size** and should stay unbuilt until a
measurement says otherwise.

#### Known limitation: frame alignment is biased by correlated axes

The estimator assumes lateral and longitudinal acceleration are uncorrelated across a session.
Where they are not — consistent trail braking, or an oval where every corner turns the same way —
the fit absorbs part of that correlation and the angle is off by
`atan2(Σ a_lat·a_long, Σ a_long²)`. A road course run in both directions largely cancels it; an
oval does not. This is documented in `AlignFrame` and is the reason the rotation is stored rather
than baked into the samples: a better estimator can revisit it without a data migration.

#### Deliberately deferred

- **`incident` is never assigned.** It needs a segment >3σ slow with a speed collapse inside it.
  Such laps currently land as `traffic`, which excludes them from clean-lap analysis just the
  same — the label is wrong, the exclusion is right. F3 fixes the label. *(F3 shipped in Phase 2
  and this was not done — the segment times it needs now exist. See the Phase 2 record.)*
- **`traffic` is an outlier lap time, not a segment shape.** On totals alone it cannot separate
  "held up in two corners" from "drove badly everywhere", so it will also catch a genuinely poor
  lap. That trade is deliberate: a wrongly-excluded lap costs one data point, a wrongly-included
  traffic lap corrupts consistency and theoretical best for the whole session.
- **`ListLapsBySessionID` gained no SQL quality filter.** Every caller already loads all laps and
  filters in memory, so a filter parameter would add a signature change across six call sites and
  buy nothing. Worth adding when a caller needs clean laps *without* loading the rest — F8's
  personal bests is the likely first.
- **No backfill of existing rows.** Pre-Phase-1 laps stay `unclassified` and old samples keep a
  null `distance_m` until their session is recomputed. Same unassigned invalidation gap as
  Phase 0.
- **Classifier constants are uncalibrated**, like every other constant here. They live in
  `LapClassifierParams`, `DistanceMapperParams`, and `FrameAlignmentParams`.

#### Files touched

| File | Change |
|---|---|
| `internal/db/migrations/20260831000001_phase1_foundations.sql` | new — the schema above |
| `internal/service/frame_aligner.go` | new — `AlignFrame`, `FrameAlignment`, params |
| `internal/service/distance_mapper.go` | new — `DistanceMapper`, `ParseDrivingLine`, params |
| `internal/service/lap_classifier.go` | new — `ClassifyLaps`, `GroupSamplesByLap`, params |
| `internal/service/summary_computer.go` | `Compute` becomes pipeline orchestration; `scorableLaps` reads the classifier's verdict |
| `internal/model/model.go` | `LapQuality*` constants, `Lap.Quality`/`QualityReason`/`IsClean`, `TelemetrySample.DistanceM`, `Session.AccelRotation*` |
| `internal/repository/telemetry_repository.go` | `UpdateLapQualities`, `UpdateSampleDistances`, `UpdateSessionFrameAlignment`, `GetDrivingLineForSession`; new columns in all three column lists |
| `internal/service/*_test.go` | new tests for all three components, plus pipeline tests |
| `internal/service/analysis_bench_test.go` | new — the compute-cost benchmarks above |
| `internal/repository/telemetry_repository_test.go` | integration coverage for the four new statements |
| `docs/swagger.*`, `internal/db/schema.sql` | regenerated |

### Phase 2 — Time-loss attribution (shipped)

F3 segments and F4 theoretical best. This is the phase that changes the product category — the
first release where the app can tell a driver *where* the time is.

**Ships:** opportunities list, theoretical best · **Size:** ~1 week · **Status:** ✅ complete

#### What shipped

| Piece | Where | Notes |
|---|---|---|
| **Segmentation** | `internal/service/segment_computer.go` | `DeriveSegmentPlan` prefers authored `split_lines`, falling back to midpoints between detected `corners` so each segment holds exactly one corner. Boundaries crowded closer than `MinSegmentLengthM` are dropped rather than merged. A config with neither yields no plan. |
| **Segment timing** | same | `ComputeLapSegments` interpolates each boundary crossing between the two samples that straddle it, so a segment time does not quantise to the device's sample grid. Verified invariant between 10 Hz and 2 Hz recordings of the same lap. |
| **Time-loss ranking** | same | `RankOpportunities` ranks segments by median-minus-best over clean laps only. Median, not mean, so the gap is time the driver has already proved they can find. |
| **Theoretical best** | same | `TheoreticalBestMS` sums the best clean-lap time in every segment, and returns null unless *every* segment has one. |
| **Persistence** | `internal/repository/segment_repository.go` | `ReplaceSegmentsForSession` deletes and re-inserts in one transaction; `ListSegmentsBySessionID` joins `lap_number` and orders as a matrix. |
| **Endpoints** | `internal/handler/telemetry_handler.go` | `GET /sessions/:id/segments` · `GET /sessions/:id/opportunities` |

Segment times are anchored so that they sum to the lap's recorded duration. This is what makes
the theoretical best comparable to `best_lap_ms` at all: the last sample of a lap falls up to
one sample interval short of the finish line, and without the anchor every theoretical best
would carry a systematic bias against the number it is displayed next to.

The opportunities ranking is computed on read rather than stored. It is a pure function of the
persisted segments and costs ~20 µs, so storing it would buy nothing and add a second thing to
invalidate on recompute.

#### Schema

```sql
CREATE TABLE lap_segments (
  id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
  lap_id uuid NOT NULL REFERENCES laps(id) ON DELETE CASCADE,
  session_id uuid NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  segment_index smallint NOT NULL,
  entry_offset_ms integer NOT NULL,
  duration_ms integer NOT NULL,
  entry_speed_mph double precision, min_speed_mph double precision,
  exit_speed_mph double precision, max_lat_g double precision,
  max_brake_g double precision,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (lap_id, segment_index)
);
CREATE INDEX idx_lap_segments_session ON lap_segments (session_id, segment_index);

ALTER TABLE session_summaries
    ADD COLUMN theoretical_best_ms integer,
    ADD COLUMN clean_lap_count     integer,
    ADD COLUMN segment_count       smallint,
    ADD COLUMN segment_source      text;   -- 'split_lines' | 'corners'
```

`segment_count` and `segment_source` are stored rather than re-derived on read: deriving them
means resampling the driving line and projecting every boundary onto it, which is a read-path
cost and a second place for the answer to drift from the segments actually stored.

#### Compute cost — re-measured

The §6 risk row deferred the streaming rework on condition that it be re-measured once F3 added
passes over the samples. At the same worst case as Phase 1 — 48,000 samples, M3:

| Stage | Cost |
|---|---|
| Distance mapping | 311 ms |
| **Segment timing (new)** | **1.9 ms** |
| Opportunities ranking (per request) | 0.02 ms |

Segment timing is linear in samples and in segments and is negligible beside distance mapping.
**The streaming rework is still not needed** and should stay unbuilt.

#### Deliberately deferred

- **The lap classifier was not sharpened.** F2 says `traffic` becomes "slow in one or two
  segments, normal everywhere else" once segment times exist, and `incident` becomes assignable
  — both are now unblocked and neither was done. `traffic` is still an outlier lap total and
  `incident` is still never assigned. This is the most valuable follow-up on this list, and it
  is a small one now that `lap_segments` is populated.
- **No fallback for configs without a driving line.** Segmentation needs `distance_m`, so a
  config with `split_lines` but no `sample_driving_line` gets no segments even though split-line
  crossings could be detected geometrically from raw GPS. The §6 mitigation — trigger
  `DeriveGeometry` on session close for configs lacking geometry — closes this more cheaply than
  a second timing path would.
- **Segments have no provenance flag of their own.** The open call in §6 recommended a "derived"
  marker matching `geometry_source`; `segment_source` on the summary carries that at session
  level, but individual rows do not.
- **No backfill or invalidation.** Same unassigned gap as Phases 0 and 1: `DispatchIfAbsent`
  still skips when a summary exists, so a late backfill chunk leaves stale segments. Recompute
  does replace them correctly when it runs — `ReplaceSegmentsForSession` clears first — but
  nothing triggers it.
- **Constants are uncalibrated**, like every other constant here. They live in
  `SegmentComputerParams`.

#### Files touched

| File | Change |
|---|---|
| `internal/db/migrations/20260831000002_phase2_segments.sql` | new — the schema above |
| `internal/service/segment_computer.go` | new — plan derivation, segment timing, ranking, theoretical best, params |
| `internal/repository/segment_repository.go` | new — `SegmentRepository` |
| `internal/service/distance_mapper.go` | `DistanceAt` added for projecting fixed track features |
| `internal/service/summary_computer.go` | `Compute` gains a segments stage; geometry loaded once and the mapper reused; `GetDrivingLineForSession` → `GetConfigGeometryForSession` |
| `internal/service/telemetry_service.go` | `GetSegments`, `GetOpportunities` |
| `internal/handler/telemetry_handler.go` | the two endpoints |
| `internal/model/model.go` | `LapSegment`, `SegmentOpportunity`, `ConfigGeometry`, the two response types, four summary fields |
| `internal/repository/telemetry_repository.go` | geometry accessor widened; four new summary columns |
| `internal/service/segment_computer_test.go` | new — 22 tests |
| `internal/repository/segment_repository_test.go` | new — integration coverage for the new statements |
| `internal/service/summary_computer_test.go` | four pipeline tests for the segments stage |
| `internal/service/analysis_bench_test.go` | the two benchmarks above |
| `docs/swagger.*`, `internal/db/schema.sql` | regenerated |

### Phase 3 — Scoring v2

F5, on clean inputs, with calibration against seeded and real sessions before release.

**Ships:** four trustworthy scores + confidence · **Size:** ~1 week

### Phase 4 — Coaching detail

F6 corner metrics, F9 g-g and heatmap. Cheap, visual, and they make the Phase 3 scores explicable
rather than opaque.

**Ships:** per-corner numbers, two visualisations · **Size:** ~1 week

### Phase 5 — Comparison & history

F7 delta trace, F8 personal bests and progression. F8 is the one item worth pulling earlier if
Phase 3 slips, since Pace wants it.

**Ships:** lap overlay, session-over-session progress · **Size:** ~1 week

### Parallel — F10 OBD, F11 video offset

Neither blocks anything and neither is blocked. Slot them wherever there is capacity.

**Size:** ~4 days combined

> **If only one phase gets built: Phase 2.** Time-loss attribution is the difference between an
> app that records track days and an app that improves drivers, and it is the one thing on this
> list a competitor product would recognise as table stakes.

---

## 6. Risks & open calls

| Item | Risk | Mitigation |
|---|---|---|
| Accelerometer orientation | Blocks Control, corner metrics, and the g-g plot. A mis-rotated frame produces plausible-looking but wrong numbers, which is worse than no numbers. | ✅ Done in Phase 1: `frame_aligner.go`, own tests, rotation stored on the session. Residual risk: the fit is biased where lateral and longitudinal acceleration correlate — see the Phase 1 record. |
| Configs without geometry | No `split_lines` means no segments; no `sample_driving_line` means no `distance_m`. Most of the 701 seeded configs have neither. | `DeriveGeometry` already builds a driving line and corners from uploaded laps. Trigger derivation on session close for configs lacking geometry, and degrade to lap-level analysis meanwhile — never fail the summary. |
| Summary compute cost | `GetAllSamplesForSession` loads every sample into memory. A 40-minute session at 20 Hz is ~48,000 rows, and Phase 2 onward passes over them several times. | ✅ Re-measured in Phase 2 as that row required: F3's segment pass adds 1.9 ms to a ~315 ms pipeline. The streaming rework is **still not needed**. Re-measure again if F6 or F7 add passes. |
| Recompute on backfill | `DispatchIfAbsent` skips when a summary already exists. Late-arriving backfill chunks will leave stale segments and scores. | Add explicit invalidation: clear the summary and its `lap_segments` when new samples land for a closed session, then re-dispatch. |
| Uncalibrated constants | The formulas are shaped correctly but their constants are estimates. Ship them unvalidated and scores clump. | Isolate in `ScoringParams`; validate distributions against real sessions before Phase 3 releases. |

### Decisions still open

- **Segments for configs without splits.** Auto-derive from detected corners, or require a driver
  to place splits once per config? Auto-derivation is better product and worse precision;
  recommend auto with a "derived" provenance flag, matching the existing `geometry_source`
  pattern.
- **Anonymous population statistics.** Rung 3 of the Pace reference ladder was cut along with
  leaderboards, so a first-ever visit to a track has no Pace score at all. Aggregate percentiles
  are a different thing from a public leaderboard and would close that gap — worth revisiting
  once there is enough data for it to matter.
- **Promoting OBD columns.** Whether `rpm`, `throttle_pct`, and `brake_pct` become real columns.
  Recommend yes once the frame shape stabilises.
