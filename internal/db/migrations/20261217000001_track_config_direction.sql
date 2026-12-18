-- migrate:up

-- Which way a layout is driven, derived from the order of its corners.
--
-- The corners are stored in lap order, so the polygon they trace is wound the
-- way the lap goes. The signed area of that polygon (shoelace formula, on a flat
-- local projection: x = longitude * cos(mean latitude), y = latitude) is positive
-- for counter-clockwise and negative for clockwise.
--
-- Checked against the seeded data before this was written: it reproduces the
-- direction stated in the name on 38 of 40 layouts that state one (the two
-- misses are the mislabelled pair renamed below), and it flips on all 8
-- "X" / "X reverse" pairs. The order of sample_driving_line's own points does
-- NOT follow the lap (it agreed with the names on 14 of 26), so it is not used.
--
-- NULL when there are fewer than three corners or the polygon has no area, so a
-- client never reads a guess as a fact.
CREATE OR REPLACE FUNCTION track_corners_direction(corners jsonb) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    WITH pts AS (
        SELECT (e.v->>0)::float8 AS lat, (e.v->>1)::float8 AS lng, e.ord
        FROM jsonb_array_elements(
                 CASE WHEN jsonb_typeof(corners) = 'array' THEN corners ELSE '[]'::jsonb END
             ) WITH ORDINALITY AS e(v, ord)
        WHERE jsonb_typeof(e.v) = 'array'
          AND jsonb_array_length(e.v) = 2
          AND jsonb_typeof(e.v->0) = 'number'
          AND jsonb_typeof(e.v->1) = 'number'
    ), flat AS (
        SELECT lng * cos(radians(avg(lat) OVER ())) AS x, lat AS y, ord FROM pts
    ), edges AS (
        SELECT x * coalesce(lead(y) OVER w, first_value(y) OVER w)
             - coalesce(lead(x) OVER w, first_value(x) OVER w) * y AS cross_term
        FROM flat
        WINDOW w AS (ORDER BY ord)
    )
    SELECT CASE
        WHEN (SELECT count(*) FROM pts) < 3 THEN NULL
        WHEN sum(cross_term) > 0 THEN 'ccw'
        WHEN sum(cross_term) < 0 THEN 'cw'
    END
    FROM edges
$$;

-- Generated, so it is correct for seeded, user-made and edited layouts alike and
-- can never disagree with the corners it came from. It is not writable.
ALTER TABLE track_configs
    ADD COLUMN direction text GENERATED ALWAYS AS (track_corners_direction(corners)) STORED,
    ADD CONSTRAINT track_configs_direction_check CHECK (direction IN ('cw', 'ccw'));

COMMENT ON COLUMN track_configs.direction IS
    'cw or ccw, derived from the order of corners. Null when there are fewer than three corners.';

-- Racing Xperience's two seeded layouts are labelled the wrong way round: the one
-- named CW is wound counter-clockwise and the other the reverse. Rename them to
-- match the geometry. Names are unique per track, so they cannot be swapped in
-- one step; park them first. updated_at moves so clients that sync on it see it.
UPDATE track_configs
SET name = name || ' (renaming)', updated_at = NOW()
WHERE (id, name) IN (
    ('59ad633c-d2bf-4fae-a94a-f847c8b7fda4', 'CW'),
    ('b9e004b6-5da7-49f6-aad4-a7bf8b76a65b', 'CCW'));

UPDATE track_configs
SET name = CASE id
        WHEN '59ad633c-d2bf-4fae-a94a-f847c8b7fda4' THEN 'CCW'
        WHEN 'b9e004b6-5da7-49f6-aad4-a7bf8b76a65b' THEN 'CW'
    END
WHERE id IN ('59ad633c-d2bf-4fae-a94a-f847c8b7fda4', 'b9e004b6-5da7-49f6-aad4-a7bf8b76a65b')
  AND name LIKE '% (renaming)';

UPDATE tracks SET updated_at = NOW()
WHERE id IN (SELECT track_id FROM track_configs
             WHERE id IN ('59ad633c-d2bf-4fae-a94a-f847c8b7fda4', 'b9e004b6-5da7-49f6-aad4-a7bf8b76a65b'));

-- migrate:down

UPDATE track_configs
SET name = name || ' (renaming)', updated_at = NOW()
WHERE (id, name) IN (
    ('59ad633c-d2bf-4fae-a94a-f847c8b7fda4', 'CCW'),
    ('b9e004b6-5da7-49f6-aad4-a7bf8b76a65b', 'CW'));

UPDATE track_configs
SET name = CASE id
        WHEN '59ad633c-d2bf-4fae-a94a-f847c8b7fda4' THEN 'CW'
        WHEN 'b9e004b6-5da7-49f6-aad4-a7bf8b76a65b' THEN 'CCW'
    END
WHERE id IN ('59ad633c-d2bf-4fae-a94a-f847c8b7fda4', 'b9e004b6-5da7-49f6-aad4-a7bf8b76a65b')
  AND name LIKE '% (renaming)';

ALTER TABLE track_configs
    DROP CONSTRAINT track_configs_direction_check,
    DROP COLUMN direction;
DROP FUNCTION track_corners_direction(jsonb);
