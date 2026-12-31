-- migrate:up

-- What drivers send from "Report a problem": their note and the app's own log.
-- Written by the app and read with scripts/problem-reports.sh. No endpoint
-- returns them.
CREATE TABLE problem_reports (
    -- Made by the app, so sending again after a timeout doesn't add a second one.
    id          UUID        PRIMARY KEY,
    user_id     UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    message     TEXT        NOT NULL,
    app_version TEXT        NOT NULL,
    platform    TEXT        NOT NULL,
    log         TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_problem_reports_user_created ON problem_reports (user_id, created_at DESC);
CREATE INDEX idx_problem_reports_created ON problem_reports (created_at DESC);

-- migrate:down

DROP TABLE IF EXISTS problem_reports;
