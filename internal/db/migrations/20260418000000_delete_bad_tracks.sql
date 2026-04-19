-- migrate:up

DELETE FROM track_configs
WHERE track_configs.split_lines IS NULL
  AND track_configs.corners IS NULL;

DELETE FROM track_configs
WHERE jsonb_array_length(track_configs.corners) < 5
  AND track_configs.sample_driving_line IS NULL;

DELETE from tracks
WHERE id NOT IN (SELECT track_id FROM track_configs);
-- migrate:down