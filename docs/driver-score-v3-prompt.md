# Driver score v3 — client handoff (RaceLine app)

Backend change in perseus; nothing to migrate client-side, but the summary payload changed.

- New field `score_execution` (0–10, optional): best clean lap vs theoretical best. When null, `score_reasons.score_execution` is `insufficient_laps` or the new `no_segments`. Add an Execution card; see `docs/score-drilldowns.md` §05.
- `score_improvement` is still returned but no longer feeds `score_overall`. Show it as a trend badge, not as a weighted score.
- New overall weights: Pace 0.35, Consistency 0.25, Control 0.25, Execution 0.15.
- `score_version` 4 rows are not comparable to version 3: Consistency is detrended, Control uses clean laps only, and cool-down laps are now classified as `in`.
- Old sessions are recomputed lazily when their layout is next rescored, so expect a mix of 3 and 4 for a while.
