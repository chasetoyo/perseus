-- migrate:up

-- Some imported files carry acceleration divided by gravity twice, so 1.3 G reads
-- as 0.13. The summary job now detects that against GPS and corrects the stored
-- samples. The jobs that fix existing sessions are the ones queued by
-- 20261223000001.
ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS accel_scale double precision;

COMMENT ON COLUMN sessions.accel_scale IS
    'Factor the stored acceleration was multiplied by to put it in G. Null when it was recorded in G.';

-- migrate:down

-- Puts back the values as recorded.
UPDATE telemetry_samples t
SET accel_x = t.accel_x / s.accel_scale,
    accel_y = t.accel_y / s.accel_scale,
    accel_z = t.accel_z / s.accel_scale
FROM sessions s
WHERE s.id = t.session_id AND s.accel_scale IS NOT NULL;

ALTER TABLE sessions
    DROP COLUMN IF EXISTS accel_scale;
