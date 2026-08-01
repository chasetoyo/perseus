-- migrate:up

-- Finish what 20260418000000_delete_bad_tracks.sql set out to do.
--
-- Its second statement was:
--
--   DELETE FROM track_configs
--   WHERE jsonb_array_length(track_configs.corners) < 5
--     AND track_configs.sample_driving_line IS NULL;
--
-- `jsonb_array_length(NULL)` is NULL, not zero, so `NULL < 5` is NULL and the
-- row is never matched. Configs with no corners at all — the worst case the
-- statement was aimed at — are exactly the ones it skipped. 26 of them, on 20
-- tracks that have no other live config.
--
-- **Soft, not hard.** All 26 carry a start line and two split lines: they are
-- timeable, three-sector layouts that merely cannot be drawn. The list
-- endpoint already hides `deleted = true`, so the visible result matches the
-- original DELETE, while the rows stay recoverable — which matters because a
-- derivation job reading uploaded telemetry can fill in exactly what they are
-- missing, at which point they should come back rather than be re-entered.
--
-- To bring one back by hand:
--
--   UPDATE track_configs SET deleted = false, deleted_at = NULL WHERE id = '…';
--   UPDATE tracks SET deleted = false, deleted_at = NULL WHERE id = '…';

UPDATE track_configs
SET deleted = true,
    deleted_at = NOW(),
    updated_at = NOW()
WHERE deleted = false
  AND corners IS NULL
  AND sample_driving_line IS NULL;

-- A track whose last live config just went is not selectable for anything, so
-- it follows its config out of the catalog. Runs after the statement above so
-- it sees the result, and matches on the live-config count rather than on
-- what this migration touched, which also sweeps any track already left empty
-- by the 20260418000000 hard deletes.
UPDATE tracks t
SET deleted = true,
    deleted_at = NOW(),
    updated_at = NOW()
WHERE t.deleted = false
  AND NOT EXISTS (
    SELECT 1
    FROM track_configs c
    WHERE c.track_id = t.id
      AND c.deleted = false
  );

-- migrate:down

-- Restores by the same predicate, limited to seed rows so a config a driver
-- deleted for their own reasons is not resurrected. A seed config that was
-- soft-deleted by some other means and happens to match would also come back;
-- that is the cost of not carrying a per-row reason, and it is preferable to
-- leaving no way down at all.

UPDATE track_configs
SET deleted = false,
    deleted_at = NULL,
    updated_at = NOW()
WHERE deleted = true
  AND geometry_source = 'seed'
  AND corners IS NULL
  AND sample_driving_line IS NULL;

UPDATE tracks t
SET deleted = false,
    deleted_at = NULL,
    updated_at = NOW()
WHERE t.deleted = true
  AND EXISTS (
    SELECT 1
    FROM track_configs c
    WHERE c.track_id = t.id
      AND c.deleted = false
  );
