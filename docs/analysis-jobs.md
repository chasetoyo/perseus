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
| Where jobs run | Inside an HTTP request to the API, `POST /internal/jobs/run`. There is no background loop. Cloud Tasks rings that endpoint whenever a job is enqueued, and Cloud Scheduler rings it hourly as a sweeper. Because the work happens inside a request, Cloud Run gives it CPU with no `--no-cpu-throttling`. |
| Rollups | One row per driver × layout × vehicle × UTC day: that day's quickest clean lap, plus session and lap counts. |
| Other devices | A change feed, `GET /api/v1/sessions/changes?since=`, that the app polls when it opens, returns to the foreground, or opens the sessions list. No push for now. |

## Jobs

`analysis_jobs` holds two kinds:

* **`summarize_session`**: the full analysis pipeline for one session. Enqueued
  when an upload finishes, and by the first read of a missing summary. On
  success it sets
  `sessions.summary_status = 'ready'` and enqueues a `rescore_config` from the
  session's day.
* **`rescore_config`**: for one driver at one layout, from `from_day` on
  (null means the whole history):
  1. rebuild the rollups for those days from live sessions;
  2. rebuild the personal bests (one per vehicle) as the minimum over the rollups;
  3. re-score Pace and the overall for every summarised session on or after
     `from_day`. The other sub-scores and confidence depend only on the
     session's own laps and samples, so they are not touched.
  4. rewrite the driver's all-time totals in `driver_stats`, which count those
     scores.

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
* **Timeouts and instances.** A job is cut off at the lease less a margin (a
  tenth of the lease, at most 30 s), never at the lease itself: a job stopped at
  the instant its lease expires is stopped at the instant another instance may
  claim it, so a slow run would overlap its own retry. Completing or failing a
  job is **fenced on the lease the claim took**. A runner that overstays its
  lease while another instance claims the job gets `ErrLeaseLost` back, logs a
  warning, and changes nothing: not the job row, not the session's
  `summary_status`. The new owner's run is the one that counts. The lease is
  compared rather than the attempt count because releasing a re-requested job
  resets the count, so two claims can share one. Failures are recorded on a
  context that survives the request being cancelled, so a hard stop releases the
  job for retry at once instead of leaving it leased until the lease expires.
  All of this assumes one writable Postgres: claims must never go to a replica.
* **Failure** retries with doubling backoff (30 s, 60 s, …). After
  `MaxAttempts` (3) the job is marked `failed` and the session's
  `summary_status` becomes `failed`. Reading the summary does not re-enqueue a
  failed session; a new upload for it does, and so does
  `POST /api/v1/sessions/{id}/summary/retry`, which is the app's Try again.
* **Doorbell.** Enqueuing a job (and scheduling a retry) creates a Cloud Task
  that POSTs `/internal/jobs/run`. The table is the source of truth, so a task
  is only a nudge: extra, late or duplicate tasks find nothing due and return.
  If creating the task fails, the error is logged and swallowed; the sweeper
  picks the job up.
* **A run** claims jobs one at a time until none are due or the budget
  (`JOBS_RUN_BUDGET`, default 4 min, at most 4m30s) is spent. If time ran out
  with work left it rings the doorbell again and returns 200. Cloud Run's
  request timeout is 5 minutes, hence the cap. An error returns 500 and Cloud
  Tasks retries.
* **Sweeper.** Cloud Scheduler calls the same endpoint every hour. It
  recovers expired leases, lost doorbells and jobs whose retry task was never
  created.
* **Auth.** The endpoint is not a Firebase route. It accepts only a Google
  OIDC token for the configured service account and audience, and answers 404
  to anything else. Locally, `JOBS_DISPATCHER=http` uses a shared token, which
  is refused when `APP_ENV=production`.

### Running jobs locally

Set `JOBS_LOCAL_TOKEN` (any random string) to mount the endpoint. Add
`JOBS_DISPATCHER=http` and `JOBS_URL=http://localhost:8080/internal/jobs/run`
and enqueuing POSTs to your own API automatically. Without the dispatcher
nothing rings, so run by hand:

```sh
curl -X POST -H "Authorization: Bearer $JOBS_LOCAL_TOKEN" http://localhost:8080/internal/jobs/run
```

### A local sweeper (`jobs-worker`)

`docker-compose.yml` has a `jobs-worker` service that stands in for Cloud
Scheduler: it calls `POST /internal/jobs/run` every `JOBS_POLL_SECONDS` (default
15), so pending sessions, retries and missed doorbells get picked up without you
running curl. It is a tiny curl loop, so there is nothing extra to build.

1. Put `JOBS_LOCAL_TOKEN=<any random string>` in `.env`. The API and the worker
   read the same value.
2. Restart the API (`make run`), then `make jobs-worker`. It logs only runs that
   did work and any failure; `make jobs-worker-stop` stops it.

It targets an API on your machine (`host.docker.internal:8080`). For the `app`
container in the same compose file, set
`JOBS_WORKER_URL=http://app:8080/internal/jobs/run`. Like the endpoint itself it
is refused when `APP_ENV=production`.

The Cloud Tasks dispatcher always talks to Google's API, so a community
emulator is not wired up; the HTTP dispatcher covers local use.

## Rollups

`daily_lap_rollups` makes deletion cheap to recover from. A change to one day
rebuilds that day's rows and the days after it. Bests, and Pace benchmarks for
earlier days, are minima over a handful of rows rather than over every lap the
driver has driven at the layout. A benchmark reads earlier days from the
rollups and only the session's own day from the laps table.

Progress (`/me/progress`) still reads sessions and laps directly, because it is
one point per session.

## All-time stats

`driver_stats` holds one row per driver: distance, driving time, laps, tracks,
layouts, and the highest and average score. `GET /api/v1/me/stats` reads that
row and adds nothing up.

* The row is worked out again from the session summaries, never adjusted, so a
  mistake lasts only until the next change.
* The last step of every `rescore_config` rewrites it. A session with no layout
  has no re-score, so its summary job, and its deletion, rewrite it instead.
* A driver with no row gets one on their first read.
* `updating` in the response is true while the driver has a pending job.
* Deleting a layout does not rewrite it. The track and layout counts catch up at
  the driver's next session change.
* A migration that edits summaries or laps directly, without queuing jobs, must
  delete the affected `driver_stats` rows. The next read makes them again.
* The row also keeps the same totals split by track (`tracks`). A row with no
  split was saved before it existed; it counts as not saved, so the next read
  makes it again.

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
