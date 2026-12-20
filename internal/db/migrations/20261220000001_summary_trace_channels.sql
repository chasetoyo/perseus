-- migrate:up

ALTER TABLE session_summaries
    ADD COLUMN IF NOT EXISTS trace_channels text[];

COMMENT ON COLUMN session_summaries.trace_channels IS
    'Channel ids the trace endpoint can serve for the session: recorded built-ins, then obd:<key> sorted. Null on rows computed before it existed.';

-- migrate:down

ALTER TABLE session_summaries
    DROP COLUMN IF EXISTS trace_channels;
