-- migrate:up

-- A recording that stopped just past the finish line left a last lap of one
-- sample, stored as closed in 0 ms, which the app then showed as the best lap.
-- Such a lap never finished: store it like any other unclosed one.
UPDATE laps
SET ended_at = NULL, duration_ms = NULL
WHERE duration_ms <= 0 AND ended_at = started_at;

-- migrate:down

-- Not undone: these laps now look the same as ones uploaded unclosed.
SELECT 1;
