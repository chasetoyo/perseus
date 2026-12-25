-- migrate:up

-- Which way a user-made layout is driven, derived from its outline.
--
-- track_corners_direction needs three corners, and a layout made in the app has
-- none: the editor saves an outline (sample_driving_line) and timing lines. The
-- editor writes that outline in lap order, so its winding is the direction.
--
-- Reads {"points": [{"lat", "lng"}, ...], "closed": bool}. Only an explicit
-- closed: false is an open road, which has no inside and so no direction; the
-- key is absent from lines the server derives from laps, which are loops.
--
-- The inner call is schema-qualified because pg_restore runs with an empty
-- search_path and recomputes generated columns.
CREATE FUNCTION track_line_direction(line jsonb) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT CASE WHEN (line->'closed') IS DISTINCT FROM 'false'::jsonb THEN
        public.track_corners_direction((
            SELECT jsonb_agg(jsonb_build_array(e.v->'lat', e.v->'lng') ORDER BY e.ord)
            FROM jsonb_array_elements(
                     CASE WHEN jsonb_typeof(line->'points') = 'array' THEN line->'points' ELSE '[]'::jsonb END
                 ) WITH ORDINALITY AS e(v, ord)
        ))
    END
$$;

-- Corners still win. The outline is read only where geometry_source is 'user':
-- the points of a curated line do not follow the lap (see
-- 20261217000001_track_config_direction.sql).
--
-- Re-added rather than altered: SET EXPRESSION needs PostgreSQL 17. Dropping the
-- column also drops its check constraint and comment.
ALTER TABLE track_configs DROP COLUMN direction;
ALTER TABLE track_configs
    ADD COLUMN direction text GENERATED ALWAYS AS (
        CASE WHEN geometry_source = 'user'
            THEN coalesce(track_corners_direction(corners), track_line_direction(sample_driving_line))
            ELSE track_corners_direction(corners)
        END
    ) STORED,
    ADD CONSTRAINT track_configs_direction_check CHECK (direction IN ('cw', 'ccw'));

COMMENT ON COLUMN track_configs.direction IS
    'cw or ccw, derived from the order of corners, or from the outline of a user-made layout without them. Null when neither says.';

-- Clients sync on updated_at, so move it where a direction has just appeared.
UPDATE track_configs SET updated_at = NOW()
WHERE direction IS NOT NULL AND track_corners_direction(corners) IS NULL;

UPDATE tracks SET updated_at = NOW()
WHERE id IN (SELECT track_id FROM track_configs
             WHERE direction IS NOT NULL AND track_corners_direction(corners) IS NULL);

-- migrate:down

ALTER TABLE track_configs DROP COLUMN direction;
ALTER TABLE track_configs
    ADD COLUMN direction text GENERATED ALWAYS AS (track_corners_direction(corners)) STORED,
    ADD CONSTRAINT track_configs_direction_check CHECK (direction IN ('cw', 'ccw'));

COMMENT ON COLUMN track_configs.direction IS
    'cw or ccw, derived from the order of corners. Null when there are fewer than three corners.';

DROP FUNCTION track_line_direction(jsonb);
