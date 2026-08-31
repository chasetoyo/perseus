-- migrate:up

-- Scoring v1.5. Sub-scores that cannot be computed are now written as NULL
-- with a machine-readable reason instead of a fabricated 5.0, so the API can
-- distinguish "we measured 5.0" from "we had nothing to measure".
--
-- score_version pins which scorer produced a row:
--   1 = legacy (fixed 85 mph reference, sample-rate-dependent handling,
--       5.0 defaults) -- the backfill value for every existing row
--   2 = v1.5 (this migration)
ALTER TABLE session_summaries
    ADD COLUMN score_version smallint NOT NULL DEFAULT 1,
    ADD COLUMN score_reasons jsonb;

-- migrate:down

ALTER TABLE session_summaries
    DROP COLUMN IF EXISTS score_reasons,
    DROP COLUMN IF EXISTS score_version;
