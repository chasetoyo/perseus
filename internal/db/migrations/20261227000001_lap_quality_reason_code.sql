-- migrate:up

-- A stable code beside the English quality_reason, so the app can word it.
ALTER TABLE laps ADD COLUMN quality_reason_code text;

-- Existing invalid laps: each reason sentence names exactly one rule.
UPDATE laps SET quality_reason_code = CASE
        WHEN quality_reason LIKE 'only % samples' THEN 'too_few_samples'
        WHEN quality_reason LIKE 'p75 GPS accuracy %' THEN 'poor_gps_accuracy'
        WHEN quality_reason LIKE '% Hz coverage' THEN 'low_sample_rate'
        WHEN quality_reason LIKE 'covered % lap' THEN 'short_distance'
        WHEN quality_reason LIKE 'GPS lost %' THEN 'gps_lost_at_line'
    END
WHERE quality = 'invalid';

-- migrate:down

ALTER TABLE laps DROP COLUMN quality_reason_code;
