-- migrate:up

-- Rebuild personal_bests from the sessions that still exist.
--
-- Three paths left bests behind for sessions a driver no longer has: deleting
-- a session re-elected its best in a second step whose failure was only
-- logged; a summary finishing after its session was deleted could write a best
-- for it; and deleting an account soft-deleted every session but kept every
-- best, which a restored account then showed over an empty session list. All
-- three are closed in code. This clears what they already left.
--
-- A full rebuild rather than a targeted repair, because the table is entirely
-- derived: one row per driver, configuration and vehicle, holding the quickest
-- clean lap in a live session — exactly what this SELECT recomputes, and what
-- RecordSessionBests would have written had nothing gone wrong. Progress and
-- improvement figures are read live from sessions and laps, so they need no
-- repair; this is what brings the bests shelf back in line with them.
DELETE FROM personal_bests;

INSERT INTO personal_bests (
    user_id, track_config_id, vehicle_id, lap_id, session_id,
    duration_ms, achieved_at
)
SELECT DISTINCT ON (s.user_id, s.track_config_id, s.vehicle_id)
       s.user_id, s.track_config_id, s.vehicle_id,
       l.id, s.id, l.duration_ms, COALESCE(l.ended_at, s.started_at)
FROM sessions s
JOIN users u          ON u.id = s.user_id AND u.deleted = false
JOIN track_configs tc ON tc.id = s.track_config_id
JOIN laps l           ON l.session_id = s.id
                     AND l.quality = 'clean'
                     AND l.duration_ms > 0
WHERE s.deleted = false
ORDER BY s.user_id, s.track_config_id, s.vehicle_id,
         l.duration_ms ASC, COALESCE(l.ended_at, s.started_at) ASC;

-- migrate:down

-- Nothing to undo: the rows removed were bests for sessions that no longer
-- exist, and the rows written are what the live data says they should be.
