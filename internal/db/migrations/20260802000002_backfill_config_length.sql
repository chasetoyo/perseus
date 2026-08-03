-- migrate:up

-- Copy a track's stated length onto its config, but only where that copy is
-- unambiguous: exactly one live config, so there is no question which layout
-- the track's length describes.
--
-- Deliberately NOT derived from sample_driving_line. Those lines average
-- around 25 points for a ~2.8km circuit — roughly 110m between them — so
-- summing the chords cuts every corner. Measured against the track lengths
-- already in this database it comes out a median 4.8% short and up to 15.3%
-- short (Blackhawk Farms: 2660m against a stated 3140m). A length that wrong
-- presented as fact is worse than the NULL it replaced; the honest source for
-- the rest is uploaded telemetry, which samples at 10Hz rather than 110m.
UPDATE track_configs c
SET length_m = t.length_m,
    updated_at = NOW()
FROM tracks t
WHERE c.track_id = t.id
  AND c.length_m IS NULL
  AND t.length_m IS NOT NULL
  AND c.deleted = false
  AND (
    SELECT count(*)
    FROM track_configs sibling
    WHERE sibling.track_id = t.id
      AND sibling.deleted = false
  ) = 1;

-- migrate:down

-- Not reversible: the pre-migration NULL and a legitimately-copied value are
-- indistinguishable afterwards, and guessing which to clear would delete real
-- data. Re-running the up migration is idempotent, so there is nothing to
-- undo for a repeat deploy.
