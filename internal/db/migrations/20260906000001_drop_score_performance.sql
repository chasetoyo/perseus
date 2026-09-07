-- migrate:up

-- score_performance is dead weight and has been since Phase 0.
--
-- The v1 scorer computed it as average_speed / 85.0, which made the number a
-- proxy for track length rather than for driving: a flawless kart session
-- scored near zero and a mediocre Road America session scored 10. Phase 0
-- deleted scorePerformance outright rather than patch it, on the rule that a
-- score we cannot compute honestly is null with a reason and never a middle
-- value, and the column has been written as a literal NULL on every summary
-- since. Phase 3 shipped its honest replacement, score_pace, which measures the
-- session's best clean lap against the driver's own benchmark at this track
-- configuration.
--
-- Dropped ahead of score_handling, which is the other deprecated v1.5 field but
-- is not the same case: score_handling still carries a real computed value and
-- stays for one release so the app can migrate to score_control without a flag
-- day. No client can be relying on a value score_performance has not returned
-- since Phase 0, so there is nothing to migrate off first.
--
-- No score_version bump: removing a field that nothing reads and that held no
-- value changes no computed number.

ALTER TABLE session_summaries DROP COLUMN score_performance;

-- The null reason recorded alongside it goes too, so that a client iterating
-- score_reasons does not find an entry for a field the response no longer has.
UPDATE session_summaries
SET score_reasons = score_reasons - 'score_performance'
WHERE score_reasons ? 'score_performance';

-- migrate:down

ALTER TABLE session_summaries ADD COLUMN score_performance FLOAT8;

UPDATE session_summaries
SET score_reasons = COALESCE(score_reasons, '{}'::jsonb)
                    || '{"score_performance":"no_reference"}'::jsonb
WHERE score_version >= 2;
