# Score Drilldowns

**Perseus → RaceLine · UI handoff**

Four sub-scores, four screens. Each one opens on a chart that *is* the score, then a ranked list of named places, then one line of context. No paragraphs of advice.

| | |
|---|---|
| migration | `20260907000002` |
| score_version | 3 (unchanged) |
| new summary fields | 11 |
| new opportunity fields | 4 |

---

## The shape every drilldown shares

All four screens are the same three blocks. Building them as one component with four configurations will be less work than building four screens, and it means a driver learns the layout once.

### 1 · The hero chart is the score

Not an illustration of the score — the actual measurement, drawn. Consistency's dot strip *is* the spread the number came from. Improvement's trend line is the fitted line, shipped from the server so it cannot disagree with the score printed above it. A driver who sees their own laps in the picture stops arguing with the number.

### 2 · A ranked list of at most three named places

This is the "how do I improve" answer, and it is a corner label and a number — never prose. `T3 · 4 mph down`. Three rows maximum: a ranked list of twelve is a spreadsheet, and nobody practices twelve things. Each row taps through to the lap overlay for that corner.

### 3 · One context chip

What the score was measured against, or how much to trust it. Small, at the bottom, always present.

> **Score scale.** Every sub-score is 0–10 with one decimal. 5.0 is deliberately the neutral midpoint for Pace and Improvement — matching your benchmark, or a flat session. It is not a grade out of ten and should never be rendered as a percentage or as stars.

---

## 01 · Pace — weight 0.35

```
5 + 5·tanh((reference_ms / best_clean_lap_ms − 1) / 0.04)
```

Your best clean lap against *your own* benchmark at this configuration — never an absolute speed. Matching the benchmark is 5.0; 4% quicker is about 8.8. Because it is one lap against one number, the score alone says nothing actionable. The drilldown's whole job is to decompose that single gap into places.

![Pace hero card — gap waterfall](score-drilldowns/pace-gap-waterfall.png)

*The middle bar is today. The bottom bar is the lap the driver has already driven in pieces — the gap between those two is recoverable this afternoon, and it is the most motivating number the summary carries.*

### Hero — gap waterfall

Three horizontal bars on a shared time axis: **reference PB**, **best lap today**, **theoretical best**. Bar length proportional to lap time, with the axis zeroed near the fastest of the three so the differences are visible (a zero-based axis makes three ~92-second laps look identical).

The read is instant and it separates two very different sessions: "I am slower than I was in May" (best-today bar longer than the PB bar) versus "I have a fast lap in me and haven't strung it together" (theoretical best well under best-today).

| Field | Status | Notes |
|---|---|---|
| `pace_reference_ms` | shipped | The benchmark bar. Null on a first-ever visit — see empty states. |
| `best_lap_ms` | shipped | Best clean lap of this session. |
| `theoretical_best_ms` | shipped | Sum of the driver's best time in every segment. Null when the config has no segment geometry — then show two bars, not a placeholder. |

### Ranked list — where the gap lives

Two sources, and prefer the second where the config has corners, because it is more coachable.

`GET /sessions/:id/opportunities` returns `opportunities[]` already sorted by `loss_ms` descending. Render the top three as `Sector 4 · 0.34s available · best on lap 8`.

`GET /sessions/:id/corners` returns `summaries[]` sorted by `deficit_mph` descending. Render as `T3 · 4 mph down on your own best`. Speed beats time here: "you are 4 mph down in T3" changes the next lap, "you are 0.2s down in sector 2" does not say what to do.

| Field | Status | Notes |
|---|---|---|
| `opportunities[].loss_ms` | shipped | Median minus best in that segment — time the driver has already proved they can find. |
| `summaries[].deficit_mph` | shipped | Best minus median apex speed in that corner. |
| `summaries[].median_brake_point_m` | shipped | Secondary line on the row. A low apex speed with an *early* brake point is a different mistake from one with a late brake point, and only the second is fixed by braking later. |

### Context chip

Driven by `pace_reference_source`:

| value | chip copy |
|---|---|
| `personal_best_vehicle` | "vs. your best here in the Miata" — no caveat, this is an exact comparison. |
| `personal_best_scaled` | "estimated from your best in the M3" — this is a power-to-weight estimate and must be labelled. Do not present it as a measurement. |

> ⚠️ **Never invent a benchmark.** If `pace_reference_ms` is null the score is null too, and the correct screen is the empty state — not a comparison against another driver, a track record, or a target time.

---

## 02 · Consistency — weight 0.25

```
10 · 0.5^(consistency_rmad / 0.012)
```

From v4, with 5 or more clean laps the spread is measured around the driver's Theil–Sen lap-time trend, and the result is the smaller of the raw and detrended spreads — so steadily getting faster is not punished as inconsistency, and detrending can never score worse than raw.

How repeatable the clean laps were, measured as a relative median absolute deviation — a spread statistic one traffic lap cannot wreck. The curve halves every 1.2%: a 0.6% spread scores 7.1, 1.2% scores 5.0, 2.4% scores 2.5. The gaps that matter to a driver are at the tight end, which is why the curve spends its resolution there.

![Consistency hero card — lap time strip](score-drilldowns/consistency-lap-strip.png)

*Filled dots are clean laps; hollow dashed dots are excluded, positioned at their real times so the driver sees why. Tapping one shows its `quality_reason`.*

### Hero — lap time strip

Every lap as a dot, lap number on x, lap time on y. Draw the median line and shade the `±consistency_spread_ms` band around it. A driver reads their own scatter in about two seconds — this is the single highest-value chart in the whole set, because the number "7.1" carries no units and "your laps land within ±0.42s" does.

**Show excluded laps.** Hollow, dashed, at their true position, labelled with `quality_reason` on tap. Hiding them makes the classifier look arbitrary; showing them makes it look careful, and heads off "why does it say 9 laps when I did 12".

| Field | Status | Notes |
|---|---|---|
| `consistency_spread_ms` | **new** | The ± band, in milliseconds. This is the headline sentence: "your laps land within ±0.42s". Use this, not the rMAD, in any copy shown to a driver. |
| `consistency_rmad` | **new** | The same spread as a fraction of the median — the dimensionless input to the score curve. Use it only to compare two sessions at different tracks; never render it raw. |
| `clean_lap_count` | shipped | How many dots are filled. Pair with `lap_count` to explain the excluded ones. |
| `GET /sessions/:id/laps` | shipped | The dots themselves, with `quality` and `quality_reason` per lap. |

### Ranked list — the corner you can't repeat

Session-level spread is the headline; **per-segment spread is the answer**, and it is new. Sort `opportunities[]` by `spread_ms` descending — a different order from the Pace screen, which sorts the same array by `loss_ms`.

That difference is the point and worth saying in the UI: `loss_ms` is Pace's question (how much time is available here), `spread_ms` is Consistency's (how reliably do I repeat this at all). A segment can be repeatable and slow, or fast on its day and wildly variable, and the two want different practice.

Row: `Sector 4 · swings ±0.51s · lap 2 to lap 9`, tapping through to the best-vs-worst overlay.

| Field | Status | Notes |
|---|---|---|
| `opportunities[].spread_ms` | **new** | Per-segment median absolute deviation, same statistic as the session figure at a smaller scale. Resistant to one bad lap. |
| `opportunities[].worst_ms` · `worst_lap_number` | **new** | With `best_lap_number`, the two laps to overlay. This is the tap target: the driver's own two attempts at the same corner, which is the most direct way to show what they did differently. |
| `GET /sessions/:id/delta?lap=N&reference=M` | shipped | The overlay itself — distance-indexed delta, both speed traces, both ground paths for the map. |

> ✅ **Deep link.** `reference` accepts a lap number, so the worst-vs-best overlay is one call: `?lap=2&reference=9`.

---

## 03 · Control — weight 0.25

```
0.60 · control_grip_score  +  0.40 · control_smooth_score
```

Computed from clean-lap samples only (v4): out-laps, cool-downs and traffic laps no longer shape it.

The easiest screen to build, because the score already *is* a picture. Grip utilisation asks whether the friction circle is being filled or only its axes — the classic "you are not braking and turning at the same time". Smoothness asks how abruptly load is applied. Both are dimensionless, so neither moves when the driver switches phones, cars, or tracks.

This is also the only score a free drive can earn, and the reason a free-drive summary is worth computing at all.

![Control hero card — g-g diagram](score-drilldowns/control-gg-diagram.png)

*Shade the sectors whose `envelope_g` is at or near zero. The scorer deliberately records a never-loaded sector as zero rather than skipping it — "the driver never braked while turning right" is a finding, not missing data.*

### Hero — the g-g diagram

`GET /sessions/:id/analysis/gg` returns the exact envelope the score was computed from, so the picture and the number cannot disagree. Draw the 16-sector envelope polygon against a radius of `peak_g`, with the downsampled `points[]` scatter faint underneath.

**The empty sectors are the whole coaching moment.** Shade them, count them, and name what they mean — an empty upper diagonal is "you don't trail brake". Without that annotation the plot is a pretty blob; with it, it is the most specific piece of advice the app gives.

| Field | Status | Notes |
|---|---|---|
| `sectors[].envelope_g` · `angle_rad` | shipped | The polygon. Sector 0 is centred on pure positive longitudinal, running counter-clockwise toward pure lateral. |
| `peak_g` · `roundness` | shipped | The scale to draw against, and the 0–1 fill figure. Also mirrored onto the summary as `control_peak_g` / `control_roundness` so the session card can show them without a second request. |
| `aligned` | shipped | **Hard gate.** False means the accelerometer frame could not be rotated into the vehicle's and the plot is a rotated blob. Show a "check your phone mount" banner and suppress the diagram — a mounting angle read as a driving flaw is the worst failure this screen can have. |

### Split the score into its two halves

Two bars, not one number. They fail for opposite reasons and need contrary advice, which the 60/40 blend erases: a 5.8 is a driver who fills the friction circle but stabs at it, *or* one who is silky and never leans on the car.

| Field | Status | Notes |
|---|---|---|
| `control_grip_score` | **new** | 0–10, pre-weight. Low means an unused friction circle — lap time left on the table. Label it "using the car". |
| `control_smooth_score` | **new** | 0–10, pre-weight. Low means abrupt inputs, which mostly costs tyres rather than lap time. Label it "smoothness", and weight the advice accordingly — this is the less urgent half. |
| `control_roundness` | **new** | 0–1. `control_grip_score` is exactly ten times this; use whichever suits the control. |
| `control_peak_g` | **new** | p95 acceleration magnitude. Good as a standalone stat tile — drivers like it. |

### Third block — where on track

`GET /sessions/:id/analysis/trace?channel=lat_g` colours the ground path by lateral load, giving "you never trail-brake" a location. Same `aligned` gate applies.

---

## 04 · Improvement — reported, weight 0

```
5 + 5·tanh(improvement_gain_pct / 2.0)
```

Did the driver get faster across the session, fitted with a Theil–Sen slope so one traffic lap cannot flip the sign. A flat session is 5.0; a steady 2% quicker from first lap to last is about 8.8.

From `score_version` 5, only the part of the trend that stands out from lap-to-lap variation is scored (the end of Sen's confidence range nearest zero, one standard deviation wide). A trend that could easily be chance scores 5.0, so the score can be milder than the fitted line looks: do not caption a 5.0 with "slower by the end".

Improvement is shown but does not feed `score_overall` (v4): it overlaps Consistency, and a flat session would otherwise be capped. Present it as a trend badge.

This is the one score a slow beginner can max out, and that is why it exists. Every other sub-score rewards a driver for already being good; a first-time track-day driver who takes two seconds off their lap over an afternoon has done exactly the thing the app is for. Give this screen warmth the others don't have.

![Improvement hero card — lap times with fitted trend](score-drilldowns/improvement-trend.png)

*The line comes from the server. Do not fit your own — a client-side regression is a second implementation free to disagree with the score printed above it.*

### Hero — lap times with the fitted trend

Same dot strip as Consistency, with the trend line drawn over it. The line is fully specified by two new fields:

```
y = improvement_intercept_ms + improvement_slope_ms_per_lap · lap_number
```

Evaluate at the first and last clean lap numbers and draw the segment. Annotate it in human units — **"−0.51s per lap"** — because a slope in ms/lap is not something a driver thinks in.

| Field | Status | Notes |
|---|---|---|
| `improvement_slope_ms_per_lap` | **new** | Negative means getting faster. Render as seconds with an explicit sign and a direction word: "0.51s quicker each lap", never a bare "−510". |
| `improvement_intercept_ms` | **new** | Lap time at lap zero. Only exists so the line can be drawn; never show it to a driver. |
| `improvement_gain_pct` | **new** | Total gain across the session as a percentage of a typical lap. Positive means faster. Good subtitle: "2.4% quicker by the end". |

### Second block — first three vs last three

Two numbers and a delta, computed client-side from the lap list. Easier to read than a slope and it is the sentence a driver repeats in the paddock: `1:34.8 → 1:32.4`.

### Third block — the session in context

`GET /progress?track_config_id=&vehicle_id=` returns one `ProgressPoint` per session at this configuration. A within-session 5.0 sitting on top of a six-session downward trend is a completely different story from a 5.0 in isolation, and this is where the app earns its retention — a single-session file browser structurally cannot tell it.

| Field | Status | Notes |
|---|---|---|
| `points[].best_lap_ms` · `session_date` | shipped | The cross-session chart. Only sessions with a clean lap appear. |
| `personal_best_ms` · `improvement_ms` | shipped | Both null with only one session, where "improvement" has no meaning. Show the single dot and no trend. |

---

## 05 · Execution — weight 0.15

```
10 · 0.5^(gap_pct / 1.5),  gap_pct = (best_lap_ms − theoretical_best_ms) / theoretical_best_ms · 100
```

How close the best clean lap came to the sum of the driver's best segments: 0 % → 10, 1.5 % → 5, 3 % → 2.5. Field: `score_execution`. Null with `insufficient_laps` below 3 clean laps and `no_segments` when the layout has no segments. The gap grows with segment and lap count, so the constant is a first guess.

---

## 05 · Confidence — gate, not a score

```
cbrt( clean_lap_factor · gps_factor · sample_rate_factor )
```

Confidence deserves its own drilldown because it tells the driver to fix their *recording* — remount the phone, get a clearer sky, raise the sample rate — which is a completely different action from driving better. Every other screen says "drive differently"; this one says "your data is thin".

It is a geometric mean, so one bad input drags the whole figure down. That is deliberate: twenty laps at 3 Hz and 40 m accuracy should not read as trustworthy just because the lap count is high.

![Confidence hero card — three input bars](score-drilldowns/confidence-bars.png)

*Three bars name the culprit. Here the lap count is fine and the GPS is the problem, which is a fixable, physical thing — and no amount of driving will move it.*

### Three bars, raw values, plain advice

Show the measured value under each bar, not a normalised 0–1. "GPS ±14 m" tells a driver to remount their phone; "0.31" tells them nothing. Fill each bar against these thresholds, which are the scorer's own:

| Input | field | 0% fill at | 100% fill at |
|---|---|---|---|
| Clean laps | `clean_lap_count` | 2 or fewer | 8 or more |
| GPS accuracy | `gps_accuracy_p75_m` | 15 m or worse | 5 m or better |
| Sample rate | `sample_rate_hz` | 2 Hz or below | 10 Hz or above |

| Field | Status | Notes |
|---|---|---|
| `gps_accuracy_p75_m` | **new** | 75th-percentile reported accuracy — p75 so a few bad fixes under a bridge don't condemn a well-located session. |
| `sample_rate_hz` | **new** | Effective rate: samples over elapsed time, not the rate the device claims. A phone promising 20 Hz and dropping half its samples is a 10 Hz phone here. |
| `score_confidence` | shipped | The 0–1 combined figure. Below 0.30, `score_overall` is withheld. Below 0.70 (four clean laps or fewer, or a poor recording) the app dims every score and says "Low confidence". |

> ⚠️ **The critical distinction on the session list.** A null `score_overall` does *not* mean "not computed yet" — that is what `summary_status` is for. It can mean the analysis finished and confidence fell below the floor. `SessionSummaryBrief` carries `score_confidence` alongside `score_overall` precisely so the list can tell the two apart, and `score_overall_reason` gives the reason directly (the `score_overall` entry of `score_reasons`). "Still analysing…" and "not enough signal to score this" must render differently.

---

## Empty states are content

The scorer never fabricates a neutral 5.0 — a score it cannot compute is null with a reason in `score_reasons`, keyed by the score's JSON field name. Treat these as first-class copy. "Pace unavailable — this is your first visit to Laguna Seca" is a better screen than a grey dash, and it tells the driver what would make it appear.

| `score_reasons` value | What to say |
|---|---|
| `no_reference` | "First time here. Come back and we'll show you how much quicker you've got." The benchmark appears after this session banks a personal best. |
| `insufficient_laps` | Name the threshold: every score needs 3 clean laps, Improvement needs 4. "Three more clean laps and we can show your trend." |
| `no_laps` | This is a free drive, not a broken session. Render a distinct card — distance, top speed, Control — never a scorecard with three blanks in it. |
| `insufficient_samples` | "Not enough telemetry." Usually a very short session. |
| `no_grip_envelope` | The accelerometer never described a usable friction circle — often a session spent parked. Pair with the phone-mount prompt. |
| `low_confidence` | Only ever on `score_overall`. Sub-scores are still shown; the headline is withheld. Link straight to the Confidence drilldown. |
| `no_subscores` | Nothing was scorable. Show the measurements — distance, top speed — and no scores at all. |

> **Weights redistribute.** When a sub-score is null its weight is spread across the survivors, so a first visit produces a correctly-scaled overall over three scores rather than a penalty for the missing fourth. The UI should show three cards, not four with one greyed out.

---

## Build order

Ranked by value delivered per unit of work, not by the order the scores appear on the card.

1. **Consistency.** One new field does almost all the work — `consistency_spread_ms` turns an abstract 7.1 into "±0.42s", and the lap strip is a scatter plot you already have the data for.
2. **Control.** The g-g endpoint has shipped for a while and returns a drawable polygon. The only new work is shading the empty sectors and splitting the two halves into bars.
3. **Pace.** Three bars plus a ranked list, all from shipped endpoints. More screen to design than the others but no new concepts.
4. **Improvement.** Needs the cross-session `/progress` chart to be worth much, which is a second screen's worth of work.
5. **Confidence.** Small, and the one most likely to be cut — don't. It's the only screen that explains a missing headline score.

---

## One open decision

**Existing summaries carry null components until they are rescored.** The new fields are populated by the analysis pipeline, and the sweeper only picks up sessions that have *no* summary — so every session already analysed will return null for all eleven new fields.

Nothing breaks: the drilldowns degrade to the empty states above, and any future recompute fills them in. But it does mean the feature launches blank for a driver's existing history, which is most of what they'll tap on first.

Backfilling means clearing those summary rows so the sweeper re-drives them, which briefly removes scores from the session list until it catches up — 50 sessions per pass, at a five-minute interval. That trade is a product call rather than a technical one, so it hasn't been made here.

> **Recommendation:** ship the UI against new sessions first and watch the drilldowns in the wild for a week. If they hold up, run the backfill overnight when the temporary gap in the session list costs nothing.
