# Analysis jobs, rollups and cross-device sync

How Perseus keeps scores, bests and progress correct when sessions are added
or deleted, and how a second device finds out.

## What was wrong

* **Summaries ran in a goroutine behind a Redis lock**, started by whichever
  request noticed a summary was missing. A restart, a scale-to-zero or a Redis
  flush lost the work silently.
* **Nothing re-scored after a deletion.** Pace measured a session against the
  driver's best from *every other* session, so deleting one could leave other
  sessions scored against a lap that no longer exists. Personal bests could
  outlive their session too (fixed in #31).
* **Other devices never heard about deletions or re-scores** except by a full
  re-download of the session list, and the summaries they had cached stayed
  stale.

## Decisions

| | Decision |
|---|---|
| Pace benchmark | The driver's best from sessions that **started before** this one. A score only moves when that earlier history changes, and a re-score always gives the same answer. Setting a new best no longer lowers older sessions' Pace. |
| Where jobs live | A Postgres table, `analysis_jobs`. A job is enqueued in the same transaction as the change that needs it. The Redis lock and the goroutine are gone; Redis is now only for rate limiting. |
| Where jobs run | In the API process, because it is the only thing deployed. The telemetry worker runs the same loop when it is deployed; `FOR UPDATE SKIP LOCKED` keeps them from taking the same job. |
| Rollups | One row per driver × layout × vehicle × UTC day: that day's quickest clean lap, plus session and lap counts. |
| Other devices | A change feed, `GET /api/v1/sessions/changes?since=`, that the app polls when it opens, returns to the foreground, or opens the sessions list. No push for now. |

## Jobs

`analysis_jobs` holds two kinds:

* **`summarize_session`**: the full analysis pipeline for one session. Enqueued
  when a live session closes or the sweeper closes it, when an upload finishes,
  and by the first read of a missing summary. On success it sets
  `sessions.summary_status = 'ready'` and enqueues a `rescore_config` from the
  session's day.
* **`rescore_config`**: for one driver at one layout, from `from_day` on
  (null means the whole history):
  1. rebuild the rollups for those days from live sessions;
  2. rebuild the personal bests (one per vehicle) as the minimum over the rollups;
  3. re-score Pace and the overall for every summarised session on or after
     `from_day`. The other sub-scores and confidence depend only on the
     session's own laps and samples, so they are not touched.

  Enqueued by a deletion (in the delete's transaction, from the deleted
  session's day) and after every summary.

Mechanics:

* **One live job per target.** Partial unique indexes allow one pending job
  per session and one per (driver, layout). A second request merges into the
  first; for rescores the earlier `from_day` wins.
* **Claiming** sets a lease (`locked_until`) in the same statement that selects
  the rows with `SKIP LOCKED`. A job whose holder died is claimable again once
  its lease expires.
* **Completion** deletes the row only if `updated_at` is unchanged since the
  claim. If the work was requested again meanwhile, the job is released to run
  once more, so no request is lost.
* **Failure** retries with doubling backoff (30 s, 60 s, …). After
  `MaxAttempts` (3) the job is marked `failed` and the session's
  `summary_status` becomes `failed`. Reading the summary does not re-enqueue a
  failed session; a new upload for it does.
* **Wake-ups.** Enqueuing from a request wakes the runner immediately. It also
  polls every 15 s, which is what picks up jobs after a restart.

### Cloud Run note

The API scales to zero and, by default, only has CPU while serving a request.
Jobs are durable, so nothing is lost while the instance sleeps: they are picked
up when it next starts or handles a request. If summaries should finish
promptly even when nobody is using the app, deploy with CPU always allocated
(`--no-cpu-throttling`), which costs more.

## Rollups

`daily_lap_rollups` makes deletion cheap to recover from. A change to one day
rebuilds that day's rows and the days after it. Bests, and Pace benchmarks for
earlier days, are minima over a handful of rows rather than over every lap the
driver has driven at the layout. A benchmark reads earlier days from the
rollups and only the session's own day from the laps table.

Progress (`/me/progress`) still reads sessions and laps directly, because it is
one point per session.

## Change feed

`GET /api/v1/sessions/changes?since=<server_time>` returns what changed since
the client's last sync, in pages:

* `sessions`: live sessions changed since `since`, 200 per page, each with its
  summary brief (including `computed_at`). A re-scored session counts as changed;
* `deleted_ids`: ids of sessions the user deleted since `since`, and nothing
  else about them. They arrive on the first page only;
* `next_cursor`: set while more pages remain. The client asks again with the
  same `since` and this `cursor`. It is opaque: a position in `(updated_at,
  id)`, so a bulk re-score that stamps many rows with one time neither repeats
  nor skips a row at a page boundary;
* `server_time`: the server's clock, **the same on every page of one walk**.
  The client keeps it and sends it back as the next `since` once the walk has
  finished. The phone's clock is never used, so a wrong one cannot skip
  changes;
* `resync_required`: the server cannot vouch for a delta. `sessions` and
  `deleted_ids` are empty and the client rebuilds from `GET /sessions`.

The server keeps no record of who synced when, and doesn't know which device
asked: the only state is the `since` the client sends. It authenticates the user
and returns that user's rows.

`resync_required` is true when `since` is missing (first install, fresh
sign-in), older than 30 days, in the future, or when more than 10,000 sessions
were deleted. There is no cap on changed sessions; they page.

The first page looks one minute before `since`. A transaction stamps
`updated_at` when it starts and is visible when it commits, so a sync in
between would otherwise step past a row that lands a moment later. Re-sending a
row is harmless; the app applies it again. A row that changes while the pages
are being read lands after `server_time`, so the next sync picks it up.

### Deletion records

Deleting a session inserts `(session_id, user_id, deleted_at)` into
`session_deletions` in the same transaction as the soft delete. It carries no
session content and has no foreign key to `sessions`, so purging soft-deleted
sessions never changes how long a device can be told. The runner deletes
records older than 30 days (`model.SessionDeletionRetention`) hourly; the feed
never reads past that window either, because `since` older than it means
resync.

What bumps `sessions.updated_at`: creating, closing or deleting a session, a
summary status change, and a re-score that changed anything. A re-score that
changes nothing leaves the row alone, so devices don't re-download it.

The session list (`GET /sessions`) carries the same `summary` brief and
`summary_status`.

## App side

* **Sync** follows `next_cursor` until it ends, applying each page, then saves
  the `server_time`. An interrupted walk saves nothing, so the next sync repeats
  it. With nothing stored, or on `resync_required`, it replaces its synced
  sessions with the full list, paged by offset and checked against the reported
  total; a walk that never agrees saves no time, so the next sync rebuilds
  again. There is no periodic rebuild.
* **Triggers:** app start, return to the foreground, and opening the sessions
  tab or pulling to refresh. A delete on this device also refreshes personal
  bests and progress.
* **Cache invalidation:** when a session's brief arrives with a different
  `computed_at` from the cached one, the cached detailed summary and laps are
  marked stale and refetched the next time they are shown. After a sync that
  changed anything, the personal bests and progress views are refetched.

## Migration

`20261215000003_analysis_jobs_and_rollups`:

* adds `sessions.summary_status` / `summary_attempts`, if missing;
* creates `analysis_jobs`, `daily_lap_rollups` and `session_deletions`, builds
  the rollups from live data, and backfills deletion records for sessions
  deleted in the last 30 days;
* enqueues a full-history `rescore_config` for every driver and layout, so
  every existing Pace is recalculated under the new benchmark;
* enqueues a `summarize_session` for every closed session that never got a
  summary.
