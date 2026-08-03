-- Track catalog health.
--
--   psql "$DATABASE_URL" -f scripts/catalog_health.sql
--
-- Read-only. Run it before and after any import, derivation or cleanup so the
-- effect is a measured number rather than an impression — the seed's derived
-- lengths looked fine until they were checked against stated ones and came
-- out a median 4.8% short (see docs/track-data.md).

\echo '== live catalog =='
SELECT
  count(*)                                                    AS configs,
  count(DISTINCT track_id)                                    AS tracks,
  count(*) FILTER (WHERE start_line IS NULL)                  AS no_start_line,
  count(*) FILTER (WHERE split_lines IS NULL)                 AS no_split_lines,
  count(*) FILTER (WHERE corners IS NULL)                     AS no_corners,
  count(*) FILTER (WHERE sample_driving_line IS NULL)         AS no_driving_line,
  count(*) FILTER (WHERE length_m IS NULL)                    AS no_length
FROM track_configs
WHERE deleted = false;

\echo ''
\echo '== provenance =='
SELECT geometry_source,
       count(*)                                               AS configs,
       count(*) FILTER (WHERE geometry_verified_at IS NOT NULL) AS verified
FROM track_configs
WHERE deleted = false
GROUP BY geometry_source
ORDER BY configs DESC;

\echo ''
\echo '== retired, and what each is missing =='
-- These are recoverable. A config here needs only the columns showing `t`
-- filled in before it can come back; see the recovery SQL in
-- 20260802000003_retire_geometryless_configs.sql.
SELECT t.name AS track,
       c.name AS config,
       c.corners IS NULL             AS needs_corners,
       c.sample_driving_line IS NULL AS needs_driving_line,
       c.geometry_source
FROM track_configs c
JOIN tracks t ON t.id = c.track_id
WHERE c.deleted = true
ORDER BY t.name, c.name;

\echo ''
\echo '== how sparse are the driving lines we do have =='
-- Anything under roughly 40 points on a full circuit is too coarse to measure
-- distance from; it is a drawing, not a survey.
SELECT width_bucket(jsonb_array_length(sample_driving_line->'points'), 0, 80, 8) * 10 AS points_bucket,
       count(*) AS configs
FROM track_configs
WHERE deleted = false
  AND sample_driving_line IS NOT NULL
  AND jsonb_typeof(sample_driving_line->'points') = 'array'
GROUP BY 1
ORDER BY 1;

\echo ''
\echo '== candidates for telemetry-derived geometry =='
-- Live configs that a derivation job may safely overwrite: never user-edited,
-- never verified, and missing something it could supply.
SELECT count(*) AS derivable
FROM track_configs
WHERE deleted = false
  AND geometry_source IN ('seed', 'osm')
  AND geometry_verified_at IS NULL
  AND (sample_driving_line IS NULL OR corners IS NULL OR length_m IS NULL);
