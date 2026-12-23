# Session Analysis Rebuild

What Perseus needs to move from a session scorecard to real time-loss attribution — the class
of analysis Garmin Catalyst and Porsche Track Precision are built on — plus a ground-up
replacement for the four session scores, which are currently measuring the wrong things.

| | |
|---|---|
| **Branch** | `update-sessions` |
| **Scope** | circuit + free drive |
| **Excluded** | track leaderboards; hill-climb / drag-specific analysis |
| **Progress** | Phases 0–5 ✅ shipped · F10 OBD and F11 video offset not started |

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
speed, and three-axis acceleration at roughly 10 Hz. As of Phase 5 the analysis layer reads all
of it: `summary_computer.go` is orchestration over frame alignment, distance mapping, lap
classification, segment timing, corner metrics and a scoring package, and the section below is
kept as the record of what it looked like before.

### What is broken today

Four concrete defects in `internal/service/summary_computer.go`, all of which corrupt the
numbers we already show users. **All four are fixed as of Phase 0** — see
[the Phase 0 record](#phase-0--stop-showing-wrong-numbers-shipped) for what each became, and
[the Phase 3 record](#phase-3--scoring-v2-shipped) for the model that replaced the two whose fix
was only a stopgap.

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

Rung 2 needs an exponent this spec does not name. The shipped scaling is
`T_scaled = T_ref * (ptw_ref / ptw_cur) ^ 0.35`, well below linear because a lap is mostly
grip-limited corners rather than power-limited straights. It is the least defensible constant in
the model and §6 carries an open call on whether rung 2 should exist at all.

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
names the corner you cannot repeat — that arrives with F3.

❌ **Per-segment consistency was never built.** F3 shipped a ranking of median-minus-best per
segment, which names the corner where the most time is available — a different and also useful
question. Nothing reports the *spread* of a driver's times through one segment, so "the corner you
cannot repeat" is still unanswerable. It is a small addition now: the rows are in `lap_segments`
and `relativeMAD` already exists in `scoring/stats.go`.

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
>
> ✅ Satisfied in Phase 1. `AlignFrame` recovers the angle in closed form rather than by search,
> and the rotation is stored on the session rather than baked into the samples — so the read
> paths that draw this plot apply the same rotation the score was computed under, via
> `AlignmentFromSession`.

Two details the shipped implementation settles that this spec leaves open:

- **`|a_i - a_(i-1)|` is the magnitude of the change in the acceleration *vector*, not the change
  in its magnitude.** Turning the wheel at constant total load is still a rate of change the car
  and the tyres have to absorb, and reading it as zero would let a driver saw at the wheel for
  free.
- **Samples below 5 mph are excluded** (`ControlMinSpeedMPH`). A car sitting in the paddock
  contributes thousands of near-zero readings that say nothing about grip usage and drag every
  sector's percentile toward zero.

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

The shipped version fits against **lap numbers rather than clean-lap indices**, and uses the span
of those numbers where the spec writes `(n - 1)`. The difference shows up whenever a lap is
excluded: compressing laps 1, 2, 3, 5, 6 onto indices 0–4 pretends the traffic lap never happened
and quietly steepens the trend, where the span credits the driver with the improvement they made
over the ground they actually covered.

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
| **v2 — the model above** | All four sub-scores, confidence, reference ladder, free-drive path. | F2, F3, F4, frame alignment | L · ~1 week | ✅ shipped |

> **Calibration.** Every constant above — `0.04`, `0.012`, `1.5 / 4.5`, `2.0` — is a defensible
> starting point, not a measured one. Before v2 ships, run the scorer over the seeded telemetry
> in `scripts/seed_telemetry.py` plus whatever real sessions exist and check the distributions:
> each sub-score should spread across its range rather than clumping at 5.0 or pinning at 10.
> Put the constants in one exported `ScoringParams` struct so recalibration is a value change,
> not a code change, and so `score_version` can pin which set produced a row.
>
> ✅ Done in Phase 3, though not quite as written. The constants live in `scoring.Params`
> (`internal/service/scoring/params.go`) and `internal/service/scoring_params.go` was **deleted**
> rather than extended — keeping it would have left exactly the second home this note warns
> against, with v1.5's constants in one file and v2's in another. The distribution check is
> `scoring/calibration_test.go` and runs in CI; it was run against synthetic sweeps rather than
> against `scripts/seed_telemetry.py`, which is a weaker check than this note asked for and is
> recorded as such in §6. See the [Phase 3 calibration record](#calibration--run-not-assumed).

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

### F2 — Lap classification ✅ (crude in Phase 1, sharpened in Phase 3)

Label every lap so the rest of the system can ignore the ones that are not representative. This
single change is what makes Consistency, Pace, Improvement, and theoretical best trustworthy,
and none of them are worth computing without it.

The traffic rule is the interesting one, and it is why classification is *better* after segment
timing exists: a lap that is slow in one or two segments and normal everywhere else was traffic;
a lap that is slow everywhere was the driver. Ship a crude version on lap totals first, then
sharpen it once F3 lands.

Both halves are done. `ClassifyLaps` is the crude pass from Phase 1; `RefineLapQualities` is the
segment-aware second pass added in Phase 3, which is where `incident` became assignable and where
`traffic` stopped catching laps the driver simply drove badly. See
[F2 sharpening, finally done](#f2-sharpening-finally-done).

```sql
ALTER TABLE laps
  ADD COLUMN quality text NOT NULL DEFAULT 'unclassified',
  ADD COLUMN quality_reason text,
  ADD CONSTRAINT laps_quality_check CHECK (quality IN (
    'unclassified','clean','out','in','traffic','incident','invalid'));
```

- **Depends on** — nothing for v1; sharpened by F3
- **New code** — `internal/service/lap_classifier.go`
- **Touches** — `summary_computer.go`. `ListLapsBySessionID` never gained the quality filter this
  line originally predicted; see the Phase 5 record for why no caller wanted one.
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

### F5 — Scoring v2 ✅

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

### F6 — Corner metrics ✅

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

### F7 — Reference lap & delta trace ✅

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

### F8 — Personal bests & progression ✅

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

### F9 — G-G diagram & track heatmap ✅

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
  same — the label is wrong, the exclusion is right. F3 fixes the label. ✅ *Resolved in Phase 3
  by `RefineLapQualities`, two phases later than this bullet expected.*
- **`traffic` is an outlier lap time, not a segment shape.** On totals alone it cannot separate
  "held up in two corners" from "drove badly everywhere", so it will also catch a genuinely poor
  lap. That trade is deliberate: a wrongly-excluded lap costs one data point, a wrongly-included
  traffic lap corrupts consistency and theoretical best for the whole session. ✅ *Resolved in
  Phase 3: the trade no longer has to be made, because segment times can tell the two apart.*
- **`ListLapsBySessionID` gained no SQL quality filter.** Every caller already loads all laps and
  filters in memory, so a filter parameter would add a signature change across six call sites and
  buy nothing. Worth adding when a caller needs clean laps *without* loading the rest — F8's
  personal bests is the likely first. *(Still true. F8 shipped without needing one: its two
  queries filter on `quality` in their own SQL rather than through this method.)*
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
  is a small one now that `lap_segments` is populated. ✅ *Done in Phase 3, where it stopped
  being optional: "F5 on clean inputs" is only as good as the lap set underneath.*
- **No fallback for configs without a driving line.** Segmentation needs `distance_m`, so a
  config with `split_lines` but no `sample_driving_line` gets no segments even though split-line
  crossings could be detected geometrically from raw GPS. The §6 mitigation — trigger
  `DeriveGeometry` on session close for configs lacking geometry — closes this more cheaply than
  a second timing path would. *(Still open, and Phase 4 widened it: corner metrics need
  `distance_m` too, so a config with authored corners and no racing line gets neither segments
  nor corners.)*
- **Segments have no provenance flag of their own.** The open call in §6 recommended a "derived"
  marker matching `geometry_source`; `segment_source` on the summary carries that at session
  level, but individual rows do not. *(Still open. `lap_corners` has the same gap and no
  session-level equivalent at all.)*
- **No backfill or invalidation.** Same unassigned gap as Phases 0 and 1: `DispatchIfAbsent`
  still skips when a summary exists, so a late backfill chunk leaves stale segments. Recompute
  does replace them correctly when it runs — `ReplaceSegmentsForSession` clears first — but
  nothing triggers it. *(Still open through Phase 5, and now the largest item in this plan — it
  covers corners, scores and personal bests as well. See §6.)*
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

### Phase 3 — Scoring v2 (shipped)

F5, on clean inputs, with calibration before release.

**Ships:** four trustworthy scores + confidence · **Size:** ~1 week · **Status:** ✅ complete

#### What shipped

| Piece | Where | Notes |
|---|---|---|
| **The scorer** | `internal/service/scoring/` | One file per sub-score plus `params.go`, which is now the only home for a scoring constant — `internal/service/scoring_params.go` was deleted rather than left as a second one. |
| **Pace** | `scoring/pace.go` | `tanh` against a reference resolved by the ladder below. Replaces Performance, which had been null since Phase 0 for want of an honest benchmark. |
| **Consistency** | `scoring/consistency.go` | rMAD on a halving curve, over clean laps only. Needs 3 laps, up from 2: two laps have a spread but not a distribution. |
| **Control** | `scoring/control.go` | Grip roundness plus normalised jerk. `ComputeGripEnvelope` is exported because F9's g-g endpoint draws exactly it — the picture and the score are then the same measurement. |
| **Improvement** | `scoring/improvement.go` | Theil–Sen over lap *numbers* rather than clean-lap indices, so an excluded lap leaves the gap it occupied instead of pulling its neighbours together. |
| **Confidence** | `scoring/confidence.go` | Geometric mean, and a gate on the overall that is stricter than the null policy: every sub-score can be present and the overall still withheld. |
| **Reference ladder** | `internal/service/progress_service.go` | Rung 1 the same vehicle, rung 2 another vehicle scaled by power-to-weight, rung 3 nothing. Reads the laps table via `ListConfigBestsExcludingSession`, not `personal_bests` — see below. |
| **Orchestration** | `summary_computer.go` | `computeSessionSummary` takes a `summaryInputs` struct; `applyScores` is the only place that decides what is null and why. |
| **Pipeline params** | `internal/service/analysis_params.go` | `AnalysisParams` bundles all six stage parameter sets so the pipeline has one thing to configure and a calibration harness has one thing to vary. |

#### The ordering that makes Pace honest

Two decisions look like plumbing and are not.

The ladder reads the **laps table excluding this session**, not the stored personal best. A
session that had already written its own best would be benchmarked against itself and score
exactly 5.0 forever, and a recompute of an older session would silently benchmark it against a
lap driven months later. `personal_bests` remains the fast read for F8's endpoints.

And `RecordSessionBests` runs **last in the pipeline**, after the reference has been resolved.
Both halves are needed: excluding the session covers the recompute case, running last covers the
first-compute case.

#### Schema

`20260901000002_scoring_v2.sql`:

```sql
ALTER TABLE session_summaries
    ADD COLUMN score_pace            double precision,
    ADD COLUMN score_control         double precision,
    ADD COLUMN score_improvement     double precision,
    ADD COLUMN score_confidence      double precision,
    ADD COLUMN pace_reference_ms     integer,
    ADD COLUMN pace_reference_source text,   -- 'personal_best_vehicle' | 'personal_best_scaled'
    ADD COLUMN total_distance_m      double precision;
```

`score_version = 3` is v2. `score_handling` and `score_performance` stay and keep being written
for one release so the app can migrate without a flag day; both are marked `Deprecated:` on
`model.SessionSummary`. `total_distance_m` is ground covered from consecutive GPS fixes — the
headline number for a free drive, which has no lap times to report.

#### Free drive

A session with no laps gets `ReasonNoLaps` on Pace, Consistency and Improvement, distinct from
`insufficient_laps`, so the app can tell a free drive from a circuit session that went wrong and
render a different card. Control is the one score it earns, and `total_distance_m`,
`top_speed_mph`, `max_lat_g`, `max_long_g` and `peak_g` are the measurements that describe it.
(`top_accel_g` includes gravity, so it reads about 1 g parked.)

#### Calibration — run, not assumed

The §2 note made a distribution check a release prerequisite. `scoring/calibration_test.go` is
that check: it sweeps each sub-score across the range of driving it exists to distinguish and
asserts the output spreads — enough of the scale used, not clumped at 5.0, not pinned at the ends.
On the default parameter set:

| Sub-score | Range produced | At the midpoint | Pinned |
|---|---|---|---|
| Pace (±5% of benchmark) | 0.85 – 9.33 | 7% | 0% |
| Consistency (rMAD 0–4%) | 0.45 – 10.00 | 20% | 2% |
| Improvement (±4% across session) | 0.19 – 9.80 | 8% | 0% |
| Control (X-shaped → round) | 4.60 – 9.74 | 20% | 0% |

**The check earned its keep on the first run.** Control initially scored 0.00 for over half the
sweep. The cause was the fixture — it stepped the load vector between axes on consecutive
samples, which is not driving and carries enormous jerk — but chasing it surfaced a real
property worth recording: **Control has a narrower usable range than the other three, roughly
4.5–9.8 rather than 0–10.** Taking p95 *within* each 22.5° sector biases every sector toward its
highest-magnitude edge, so the envelope smooths and roundness never approaches 0 for a driver who
is merely bad rather than absent. That is a property of the formula, not a bug, but a client
rendering Control on the same 0–10 axis as Pace is showing a compressed scale, and the constants
are the place to fix it if that matters.

Confidence separates rather than blanket-passing: over a grid of lap counts, GPS accuracies and
sample rates, 55 combinations fall below the floor and 41 above.

#### What the app will notice

Three changes are visible at the API boundary and none of them is a bug. Worth stating plainly
because each will look like one to a client that has not been told.

**Sessions that used to carry an overall score now carry `null`.** The confidence floor is a
real gate: a session below roughly 2 Hz effective sample rate, or above 15 m p75 GPS accuracy, or
with fewer than three clean laps, gets `score_overall: null` with
`score_reasons.score_overall = "low_confidence"` however many sub-scores were computed. That is
the intended behaviour — a headline number a driver reads as a verdict needs inputs that can
carry it — but it means slow or sparse recordings that previously showed a number now show none.
The sub-scores are still reported; only the combined figure is withheld. This is not theoretical:
it was caught by an existing integration fixture that sampled once every thirty seconds, which
under v2 correctly produces no overall. The fixture was changed to look like a real recording
rather than the assertion weakened.

**`score_version` is now `3`, and two fields are on notice.** `score_handling` and
`score_performance` are still written but marked `Deprecated:` on `model.SessionSummary`; read
`score_control` and `score_pace` instead. The old pair is dropped one release after the app stops
reading them.

**Consistency needs one more lap than it did.** `MinLapsForConsistency` went from 2 to 3, so a
two-lap session that used to report a consistency score now reports `null` with
`insufficient_laps`. Two laps have a spread but not a distribution.

`score_reasons` gained three values a client should handle: `no_laps` (a free drive, distinct
from `insufficient_laps`), `low_confidence`, and `no_grip_envelope`.

Go callers get two constructor changes: `NewTelemetryService` and `NewTelemetryHandler` now take
`TelemetryServiceDeps` and `TelemetryHandlerDeps` rather than positional arguments, and
`NewSummaryComputer` gained corner and progress collaborators. Every new dependency is nilable and
degrades to skipping that stage, which is what makes them safe to add.

#### Deliberately deferred

- **The constants are still not fitted to real sessions.** The distributions above are measured
  against synthetic sweeps, which proves the formulas discriminate but not that the thresholds
  sit where a driver would put them. Fitting them needs a corpus of real sessions.
- **Rung 3 of the ladder is still missing.** Anonymous population percentiles were cut with
  leaderboards, so a first-ever visit to a track has no Pace score at all. The §6 open call
  stands.
- **`score_handling` and `score_performance` are still written.** They are dropped one release
  after the app stops reading them, not before. ✅ *`score_performance` was dropped in
  `20260906000001_drop_score_performance.sql` without waiting: it had held a literal null since
  Phase 0, so no client could have been reading a value off it. `score_handling` still carries a
  real value and keeps its release.*
- **No backfill.** Rows written by earlier scorers keep their `score_version` and their old
  values. Same unassigned invalidation gap as Phases 0–2.

#### Files touched

| File | Change |
|---|---|
| `internal/db/migrations/20260901000002_scoring_v2.sql` | new — the columns above |
| `internal/service/scoring/{params,stats,pace,consistency,control,improvement,confidence,handling}.go` | new — the model |
| `internal/service/scoring_params.go` | deleted — superseded by `scoring/params.go` |
| `internal/service/analysis_params.go` | new — `AnalysisParams` |
| `internal/service/summary_computer.go` | orchestration only; `summaryInputs`, `applyScores`, `totalDistanceM`, confidence inputs |
| `internal/model/model.go` | `ScoreVersionV2`, the six new summary fields, three new reasons, the two ladder-source constants |
| `internal/repository/telemetry_repository.go` | the new columns in both summary statements; `GetLapByID`, `GetSamplesForLap` |
| `internal/service/scoring/{scoring,calibration}_test.go` | new — table-driven per sub-score, plus the distribution check |
| `internal/service/summary_computer_test.go` | v2 expectations; free-drive and total-distance tests added |

#### F2 sharpening, finally done

Phase 2 named this "the most valuable follow-up on this list" and left it undone. Phase 3 needs
it, because "F5 on clean inputs" is only as good as the lap set underneath.
`RefineLapQualities` in `lap_classifier.go` runs after segment timing and re-judges two rules:

- **`incident` becomes assignable at all.** A segment ≥3σ slow *with the car's minimum speed
  inside it collapsing* is a spin or an off. Such laps used to land as `traffic` — the right
  exclusion under the wrong name.
- **`traffic` reverts to `clean` when too many segments are abnormal.** A lap slow in one or two
  places was held up; a lap slow everywhere was the driver, and excluding it was quietly deleting
  their worst laps from their own consistency score.

`out`, `in` and `invalid` are not revisited: they describe the lap's structure and telemetry, not
its pace, and segment times say nothing about any of them. A session whose config cannot be
segmented keeps the crude verdict rather than being silently reclassified on evidence that does
not exist.

The pipeline order changed to suit: classify → time segments → refine → persist → score.

### Phase 4 — Coaching detail (shipped)

F6 corner metrics, F9 g-g and heatmap. Cheap, visual, and they make the Phase 3 scores explicable
rather than opaque.

**Ships:** per-corner numbers, two visualisations · **Size:** ~1 week · **Status:** ✅ complete

#### What shipped

| Piece | Where | Notes |
|---|---|---|
| **Corner windows** | `internal/service/corner_computer.go` | `DeriveCornerPlan` projects the config's corners onto the racing line and gives each a window reaching halfway to its neighbours, capped at `MaxWindowHalfM` so a lone corner after a long straight does not annex the straight and take its entry speed from the previous corner's exit. |
| **Per-lap metrics** | same | `ComputeLapCorners` records the apex the driver *actually used* — where they reached minimum speed — alongside entry and exit speed, peak lateral and braking load, the brake point, and time on the power out. |
| **Ranking** | same | `RankCorners` orders by apex speed left on the table: best minus median over clean laps. |
| **Persistence** | `internal/repository/corner_repository.go` | `ReplaceCornersForSession` on the same delete-and-reinsert contract as segments. |
| **g-g diagram** | `internal/service/analysis_service.go` | `GetGG` returns the envelope `scoring.ComputeGripEnvelope` produces plus a strided scatter. |
| **Track heatmap** | same | `GetTrace` downsamples the GPS trace by a uniform stride, coloured by `speed` or `lat_g`. |
| **Endpoints** | `internal/handler/telemetry_handler.go` | `GET /sessions/:id/corners` · `/analysis/gg` · `/analysis/trace` |

#### Three decisions worth naming

**Apex speed, not apex time.** The corner ranking is in mph. "You are 4 mph down in T3" is an
instruction; "you are 0.2s down in T3" is a diagnosis with nothing attached to it. Minimum corner
speed is also the most predictive single input to lap time, so the ordering is both legible and
correct.

**The apex reported is the driver's, not the config's.** A driver reaching minimum speed forty
metres before the authored apex is turning in too early, and the gap between the two numbers says
so where a lap time never could.

**The g-g endpoint returns the envelope the score reads.** `ComputeGripEnvelope` is called by
both, so a driver cannot see a round plot next to a low grip score. The response also reports
`aligned`: on a session whose frame alignment failed the axes are the device's own and the plot
is a rotated blob, and a driver reading a mounting angle as a driving flaw is worse served than
one shown nothing.

#### Schema

`20260901000003_lap_corners.sql` adds `lap_corners` — a separate table rather than more columns
on `lap_segments`. A segment is wherever the config says to split, which may be a sector spanning
four corners; a corner is a corner. Where segmentation happens to be corner-derived the two align
one-to-one, but making that coincidence structural would mean a config with authored split lines
could never carry corner metrics at all. `session_summaries.corner_count` records how many
corners the config offered, for the same reason `segment_count` is stored rather than re-derived.

#### Compute cost — re-measured again

The §6 risk row deferred the streaming rework on condition that it be re-measured if F6 or F7
added passes over the samples. Both did, so here is the whole pipeline at the same worst case
Phases 1 and 2 used — 48,000 samples, M3 — with the Phase 3–5 additions in bold:

| Stage | Cost |
|---|---|
| Frame alignment | 2.6 ms |
| Distance mapping | 312 ms |
| Lap classification | 0.8 ms |
| Segment timing | 1.9 ms |
| **Corner metrics (F6)** | **4.9 ms** |
| **Control scoring (F5)** | **15.1 ms** |
| **Full pipeline** | **~337 ms** |

Control is the only sub-score whose cost scales with sample count rather than lap count — one bin
per sample for the grip envelope, one finite difference per pair for smoothness — and at 15 ms it
is still an order of magnitude below distance mapping, which continues to dominate everything.

The read paths are per-request rather than per-session, and all three are free at this size:

| Read path | Cost per request |
|---|---|
| Delta trace, 750-point grid (F7) | 0.09 ms |
| Corner ranking (F6) | 0.025 ms |
| Opportunities ranking (F3) | 0.018 ms |

**The streaming rework is still not needed** and should stay unbuilt. Nothing since Phase 1 has
moved the number that matters; if anything ever does, it will be distance mapping.

#### Deliberately deferred

- **`exit_accel_time_ms` is a proxy.** The plan asked for time at full throttle; without a
  throttle channel the accelerometer is what there is, so the column is time under sustained
  positive longitudinal acceleration. Good enough to compare one lap against another at the same
  corner, which is the only comparison it is used for. F10 replaces it.
- **Corner metrics have no provenance flag**, the same gap `lap_segments` has: a config's corners
  may be authored or derived by `DeriveGeometry`, and the rows do not say which.
- **The heatmap has no distance-aligned mode.** `distance_m` is returned per point, so a client
  can align laps itself, but the endpoint does not resample onto a shared grid the way the delta
  trace does.

#### Files touched

| File | Change |
|---|---|
| `internal/db/migrations/20260901000003_lap_corners.sql` | new — `lap_corners`, `session_summaries.corner_count` |
| `internal/service/corner_computer.go` | new — plan, per-lap metrics, ranking, params |
| `internal/repository/corner_repository.go` | new — `CornerRepository` |
| `internal/service/analysis_service.go` | new — `GetGG`, `GetTrace` |
| `internal/service/frame_aligner.go` | `AlignmentFromSession` — read paths apply the stored rotation rather than re-fitting |
| `internal/service/summary_computer.go` | a corners stage, reusing the mapper built for distance and segments |
| `internal/service/telemetry_service.go` | `GetCorners` |
| `internal/model/analysis.go` | new file — `LapCorner`, `CornerSummary`, the g-g and trace responses |
| `internal/service/{corner_computer,analysis_service}_test.go` | new |
| `internal/repository/corner_repository_test.go` | new — integration coverage |

### Phase 5 — Comparison & history (shipped)

F7 delta trace, F8 personal bests and progression. F8 was pulled ahead of Phase 3 in the end, not
after it: Pace needs a benchmark, and the benchmark is F8.

**Ships:** lap overlay, session-over-session progress · **Size:** ~1 week · **Status:** ✅ complete

#### What shipped

| Piece | Where | Notes |
|---|---|---|
| **Personal bests** | `internal/repository/progress_repository.go` | `UpsertPersonalBest` keeps whichever of the stored and offered laps is quicker, with the comparison in the `WHERE` of the `DO UPDATE` so two summaries finishing at once cannot both decide they won. |
| **Progression** | same | `ListProgress` groups clean laps by session — the unit a driver thinks in — and omits sessions with none. |
| **Recompute on delete** | same | One statement: delete the bests a session held, re-derive them from the laps that remain. |
| **Reference ladder** | `internal/service/progress_service.go` | Also serves Phase 3; see the Phase 3 record for why it reads laps rather than this table. |
| **Delta trace** | `internal/service/delta_service.go` | Both laps reduced to distance-indexed series, then walked along a shared grid. |
| **Endpoints** | `internal/handler/progress_handler.go`, `telemetry_handler.go` | `GET /me/bests` · `GET /me/progress` · `GET /sessions/:id/delta` |

#### `NULLS NOT DISTINCT`, and why it matters

`UNIQUE NULLS NOT DISTINCT (user_id, track_config_id, vehicle_id)`. Without it — SQL's default —
every best set on a session recorded without a vehicle would insert as a new row, because two
NULLs compare as different values and the `ON CONFLICT` target would never fire. A driver who has
not filled in their garage is exactly the driver who most needs a benchmark, so "no vehicle" is
treated as a value that matches itself rather than as unknown. `IS NOT DISTINCT FROM` does the
same job on every read.

#### Recompute, not cascade

Soft-deleting a session re-derives any best it held rather than letting the foreign key take it.
Cascading would erase a driver's benchmark at a track because they tidied up one session, leaving
them with none where they still hold the second-quickest lap they ever drove there — and, through
the Pace ladder, changing the score of every session that follows. The recompute runs after the
delete and its failure does not fail the request: the session is gone, which is what the driver
asked for, and a stale best is a smaller wrong than a delete that reports failure after
succeeding.

#### The delta trace

```
GET /sessions/:id/delta?lap=7&reference=session_best&points=750
```

Defaults are chosen so the response is never degenerate. `lap` defaults to the session's **last
clean lap** — the driving that just happened — rather than the best, which paired with the
default reference would compare the best lap against itself and return a flat line. `reference`
accepts `session_best`, `personal_best` (which may resolve to a lap in an entirely different
session, the comparison a single-session file browser structurally cannot make), or a lap number.

The grid spans only the distance **both** laps covered, and both are anchored to its start, so the
trace opens at zero. Extrapolating past either lap's data would invent a delta out of one
recording having begun a few metres later than the other, and that invented delta would sit
exactly where a driver looks first.

A config with no racing line yields `400` with a message saying so, rather than a trace built on
sample index that would look plausible and mean nothing.

#### Deliberately deferred

- **No predictive lap timing.** The plan names it as unlocked by F7, and it is — from the same
  resampled reference evaluated live — but it is app-side work and none of it is here.
- **`ListLapsBySessionID` still has no SQL quality filter.** Phase 1 predicted F8 would be the
  first caller to want clean laps without loading the rest; it turned out not to need one, since
  `ListConfigBestsExcludingSession` and `ListProgress` filter on `quality` in their own SQL.
- **The delta reference cannot be a lap in an arbitrary named session.** Only this session's laps
  and the stored personal best are reachable.

#### Files touched

| File | Change |
|---|---|
| `internal/db/migrations/20260901000001_personal_bests.sql` | new — `personal_bests` |
| `internal/repository/progress_repository.go` | new — `ProgressRepository` |
| `internal/service/progress_service.go` | new — bests, progression, the Pace ladder |
| `internal/service/delta_service.go` | new — `DeltaService`, `lapTrace`, `buildDelta` |
| `internal/handler/progress_handler.go` | new — `/me/bests`, `/me/progress` |
| `internal/handler/telemetry_handler.go` | `/delta`; `TelemetryHandlerDeps` replaces a positional constructor |
| `internal/service/telemetry_service.go` | `TelemetryServiceDeps`; `DeleteSession` recomputes bests |
| `internal/model/analysis.go` | `PersonalBest`, `ConfigBest`, `ProgressResponse`, `DeltaResponse` |
| `internal/service/{progress_service,delta_service}_test.go` | new |
| `internal/repository/progress_repository_test.go` | new — integration coverage for the upsert, the ladder query and the recompute |

### Parallel — F10 OBD, F11 video offset

Neither blocks anything and neither is blocked. Slot them wherever there is capacity.

**Size:** ~4 days combined

> **All six phases are built.** What remains from this plan is F10 (OBD channels) and F11 (video
> sync offset), neither of which blocks anything, plus the recompute-on-backfill gap in §6 —
> which does, and is the next thing worth doing.

---

## 6. Risks & open calls

| Item | Risk | Mitigation |
|---|---|---|
| Accelerometer orientation | Blocks Control, corner metrics, and the g-g plot. A mis-rotated frame produces plausible-looking but wrong numbers, which is worse than no numbers. | ✅ Done in Phase 1: `frame_aligner.go`, own tests, rotation stored on the session. Phases 3–5 grew what depends on it — Control, brake points, exit acceleration, the g-g plot and the `lat_g` heatmap all read the rotated axes, and `AlignmentFromSession` lets the read paths apply the same rotation the scores were computed under. A rejected fit degrades everywhere rather than failing: apex speeds and lap times need no accelerometer, and the g-g response reports `aligned: false` so the client can say so. Residual risk unchanged: the fit is biased where lateral and longitudinal acceleration correlate — see the Phase 1 record. |
| Configs without geometry | No `split_lines` means no segments; no `sample_driving_line` means no `distance_m`. Most of the 701 seeded configs have neither. | ❌ Still open, and the blast radius is now much larger than when this row was written: without `distance_m` a session gets no segments, no theoretical best, no corner metrics and **no delta trace at all** — the last returns 400 rather than degrading, because there is no honest axis to compare two laps on. The mitigation is unchanged and still unbuilt: `DeriveGeometry` already builds a driving line and corners from uploaded laps, so trigger derivation on session close for configs lacking geometry. Everything except the delta trace degrades rather than failing meanwhile. |
| Summary compute cost | `GetAllSamplesForSession` loads every sample into memory. A 40-minute session at 20 Hz is ~48,000 rows, and every phase since has passed over them again. | ✅ Re-measured through Phase 5, as this row required. At 48,000 samples on an M3: distance mapping 312 ms, Control 15.1 ms, corner metrics 4.9 ms, segment timing 1.9 ms, frame alignment 2.6 ms, classification 0.8 ms — ~337 ms in total, still dominated by distance mapping. The read paths are per-request and negligible: delta trace 0.09 ms, corner ranking 0.025 ms, opportunities 0.018 ms. The streaming rework is **still not needed** and should stay unbuilt. |
| Recompute on backfill | `DispatchIfAbsent` skips when a summary already exists. Late-arriving backfill chunks leave stale segments, corners, scores and personal bests. | ❌ Still open, and now the largest unaddressed item in this plan — it has accumulated across all six phases. Add explicit invalidation: clear the summary, `lap_segments` and `lap_corners` when new samples land for a closed session, then re-dispatch. Recompute does replace all three correctly when it runs, and re-resolves the Pace reference without benchmarking the session against itself; nothing triggers it. |
| Uncalibrated constants | The formulas are shaped correctly but their constants are estimates. Ship them unvalidated and scores clump. | ⚠️ Partly closed. Every constant is isolated in `scoring.Params` and the six stage params are bundled in `AnalysisParams`, and `scoring/calibration_test.go` proves each sub-score discriminates across the range of driving it is meant to — see the Phase 3 record for the measured distributions and the one finding it turned up about Control's compressed range. What has **not** happened is fitting the thresholds to a corpus of real sessions: the sweeps are synthetic, so they show the formulas separate drivers, not that the cut points sit where a driver would put them. |
| Confidence floor in the field | `score_overall` is withheld below 0.30 confidence. The floor is set from reasoning about what a score can carry, not from a distribution of real recordings — so nobody yet knows what share of genuine sessions fall below it. Set too high, most drivers see no headline score and the feature reads as broken. | Instrument it: log `score_confidence` and its three inputs on every summary, and check the real distribution before deciding the floor is right. It is one value in `scoring.Params`, so moving it is a value change. Sub-scores are reported either way, which limits the damage to the headline number. |
| Control's compressed range | Control cannot reach the ends of the 0–10 scale the way the other three do — measured at roughly 4.6–9.7 — because taking p95 within each 22.5° sector biases every sector toward its highest-magnitude edge. A client rendering all four on one axis is showing one of them on a shorter ruler. | Known and documented rather than fixed; the calibration test asserts the narrower spread deliberately. Fix by narrowing the sectors, taking a lower within-sector percentile, or rescaling the grip term — all `scoring.Params` changes, all needing a `score_version` bump. |

### Decisions still open

- **Segments and corners for configs without geometry.** Auto-derive, or require a driver to
  place splits once per config? Auto-derivation shipped for segments (from detected corners) and
  the recommended "derived" provenance flag exists at session level as `segment_source` — but
  individual `lap_segments` and `lap_corners` rows still carry none, so a client cannot tell an
  authored sector from an inferred one row by row.
- **Anonymous population statistics.** Rung 3 of the Pace reference ladder was cut along with
  leaderboards, so a first-ever visit to a track has no Pace score at all. Aggregate percentiles
  are a different thing from a public leaderboard and would close that gap — worth revisiting
  once there is enough data for it to matter.
- **Promoting OBD columns.** Whether `rpm`, `throttle_pct`, and `brake_pct` become real columns.
  Recommend yes once the frame shape stabilises. F6's `exit_accel_time_ms` is the first consumer
  waiting on it: a real throttle channel replaces the accelerometer proxy outright.
- **When to drop `score_handling`.** Written by the v2 path and marked deprecated, on the stated
  plan of one release. Nobody has named which release, and a deprecated column that nothing drops
  is just a column. Pick the version, tell the app, drop it — the scorer already computes
  `score_handling` only to fill it. *Its counterpart `score_performance` is resolved and gone: the
  pair was never symmetric, since `score_handling` carries a real computed value where
  `score_performance` had been a hardcoded nil since Phase 0, so there was nothing for a client to
  migrate off and no reason to make it wait. Dropped in
  `20260906000001_drop_score_performance.sql`, with no `score_version` bump — removing a field
  that held no value changes no computed number.*
- **Whether the Pace ladder should scale across vehicles at all.** Rung 2 adjusts a benchmark from
  another car by power-to-weight with an exponent of 0.35, and that exponent is the least
  defensible constant in the model — it is a guess about how lap time responds to power, on a
  quantity that is mostly grip-limited. The alternative is to drop rung 2 and let a driver's first
  session in a new car have no Pace score, which is honest but loses the score exactly when a
  driver is most curious. Recorded as `personal_best_scaled` so the app can caveat it; worth
  revisiting once there is data to fit the exponent to.
