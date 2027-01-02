# Deploying Perseus to Google Cloud

Runbook for the production deploy: Cloud Run (the API, with a small Redis sidecar
for rate limiting), Cloud SQL (Postgres), Secret Manager, and
GitHub Actions for deploys.

This setup is built to be cheap: **one** Cloud Run instance, the smallest database,
and Redis running inside the instance instead of as a paid service.

```
 phone app --HTTPS--> Cloud Run: perseus-api   (exactly 1 instance, scales to 0 when idle)
                       +- api container   (Go)
                       +- redis container (sidecar, localhost only, not shared)
                         |  private VPC only (no public IPs below this line)
                         +--> Cloud SQL Postgres 17   (private IP, TLS required)
 secrets (DB URL, Firebase key) -> Secret Manager -> injected at runtime
 GitHub Actions --keyless OIDC--> Artifact Registry + Cloud Run (main branch only)
```

No secret is ever in an image, in the repo, or in GitHub. Images are private in
Artifact Registry. Old images are deleted automatically (`deploy/gcp/registry-cleanup.json`).

**Why only one instance:** each instance has its own private Redis, so two instances
would each count rate limits separately. The service is
pinned to one instance so those stay correct. See "Scaling up" before changing that.

## Before you start

* A Google Cloud project with billing on. Use the **same project as your Firebase
  project**; it's the simplest setup.
* `gcloud` and `gh` installed and signed in (`gcloud auth login`, `gh auth login`).
* From Firebase console > Project settings:
  * **Service accounts > Generate new private key** -> save as `firebase-sa.json`.
  * **General > Web API key**.
* Run Terminal commands from the repo root.

## Cheapest option: Postgres on a free VM

`DB_MODE=vm` replaces Cloud SQL (about $10 a month) with Postgres 17 on an `e2-micro` VM,
inside Google's free tier in `us-west1`, `us-central1` and `us-east1`. Expect $0 to $4 a
month: Google's free-tier page says the VM's external IP is free, other sources say it
costs about $3.65. The free allowance is one such VM per billing account.

```sh
export PROJECT_ID=your-gcp-project-id
export FIREBASE_SA_FILE=./firebase-sa.json
DB_MODE=vm deploy/gcp/setup.sh
```

Use this in place of the command in step 2, and **pass `DB_MODE=vm` on every re-run**: the
default is Cloud SQL, which bills. Do not set `GCP_EXTERNAL_DB`. Every other step is the same.

What it creates: the private network, the VM (30 GB standard disk, fixed private address
`10.10.0.10`), and a private backup bucket named `PROJECT_ID-perseus-db-backups`. Postgres
accepts only TLS connections from the app's subnet. SSH works only through Google's IAP.
Security updates install themselves, and the VM reboots at 11:00 UTC when one needs it.

What you give up: there is no failover, so the app is down while the VM is. Backups are
nightly, so a lost disk can lose up to a day of data. With 1 GB of RAM and a shared CPU,
large imports may be slow.

**Backups** run at 10:00 UTC and are kept for 30 days. Nothing alerts you if they stop, and
old ones still expire, so check now and then that last night's file is there:

```sh
gcloud storage ls -l gs://$PROJECT_ID-perseus-db-backups
```

To take one now, or to see why one failed:

```sh
gcloud compute ssh perseus-db --zone us-west1-b --tunnel-through-iap
sudo systemctl start perseus-backup
sudo journalctl -u perseus-backup -n 50
```

**Test a restore before launch**, on your own machine:

```sh
gcloud storage cp gs://$PROJECT_ID-perseus-db-backups/FILE.dump restore.dump
docker run --rm -d --name pg-restore -e POSTGRES_PASSWORD=pw postgres:17-alpine
sleep 5
docker exec -i pg-restore pg_restore -U postgres -d postgres --no-owner --exit-on-error < restore.dump
docker exec pg-restore psql -U postgres -c 'select count(*) from sessions'
docker stop pg-restore
```

**To restore production**, copy the dump to the VM and load it into a new database, so the
damaged one is still there if you need it. First stop the API from writing, by pausing the
app or accepting that anything written meanwhile is lost.

```sh
gcloud compute scp restore.dump perseus-db:/tmp/ --zone us-west1-b --tunnel-through-iap
gcloud compute ssh perseus-db --zone us-west1-b --tunnel-through-iap
# then, on the VM:
chmod 644 /tmp/restore.dump
sudo -u postgres createdb -O perseus perseus_restored
sudo -u postgres pg_restore --no-owner --role=perseus --exit-on-error -d perseus_restored /tmp/restore.dump
sudo systemctl restart postgresql@17-main   # drops the app's open connections
sudo -u postgres psql -c 'ALTER DATABASE perseus RENAME TO perseus_damaged' \
  -c 'ALTER DATABASE perseus_restored RENAME TO perseus'
```

If the rename says the database is in use, the app reconnected: repeat the last two commands.

**To move to Cloud SQL later:** take a backup, delete the `perseus-database-url` secret, run
`setup.sh` with `DB_MODE=cloudsql`, and restore the backup into the new instance. The script
refuses to run in `vm` mode while that secret points at another database.

## What the job run erases

The hourly job run also erases what drivers deleted more than 28 days ago. Read
[deleting-data.md](deleting-data.md) before the first deploy that has it, and after
restoring a backup.

## Reading problem reports

Drivers send these from "Report a problem" in the app: a note, the app version, the phone's
system, and the app's log. No endpoint returns them. With the VM database, read them over SSH:

```sh
scripts/problem-reports.sh        # the newest 20
scripts/problem-reports.sh ID     # one, with its full log
```

Add `> report.txt` to keep a copy. The API logs `problem report received` for each one, so a
Cloud Logging alert on that text can email you. Perseus deletes a report after 90 days, when
the driver has sent 20 newer ones, or with the account.

## Free option: an external Postgres instead of Cloud SQL

For most uses, prefer the VM above: it has far more room. Cloud SQL is the only part of
the default setup that costs real money (about $10 a month, whatever your traffic). Cloud Run, Cloud Tasks, Cloud Scheduler, Secret Manager and
Artifact Registry all sit inside Google's free tiers at one-person scale. So for a
personal or testing deploy, host Postgres somewhere with a free plan and run the setup
script with `DB_MODE=external`:

1. Create a Postgres project at [Neon](https://neon.com) (or Supabase). Pick a region
   close to `REGION` (for `us-west1`, an AWS `us-west-2` region is nearest).
2. Copy the **direct** connection string, not the pooled one (pooled endpoints use
   transaction mode, which breaks prepared statements). It must end in
   `?sslmode=require`. On Supabase the direct host is IPv6-only on the free plan, which
   Cloud Run may not reach: use its session pooler (port 5432) instead.
3. Run the setup with the mode set. You are asked for the connection string (hidden
   input) and it goes straight into Secret Manager:

   ```sh
   export PROJECT_ID=your-gcp-project-id
   export FIREBASE_SA_FILE=./firebase-sa.json
   DB_MODE=external deploy/gcp/setup.sh
   ```

4. In step 3 below, also run the extra `gh variable set GCP_EXTERNAL_DB ... "true"` the
   script prints. It tells the Deploy workflow not to put the migration job on the
   private network, which does not exist in this mode. **Skip it and migrations cannot
   start.**
5. Skip step 1 below if you like (it is a local-only check), and everything else is the same.

What you give up: the database is reached over the public internet (TLS only) instead
of a private network, backups and restore are whatever the provider's free plan offers,
and free plans are small. **Neon's free plan stops accepting writes at 1 GB per project**
(December 2026). A development database with 147 sessions measured 792 MB, about 5.4 MB
a session, so expect room for fewer than 200 sessions. A free database also sleeps when
idle, so the first request after a quiet spell is slow, and its monthly compute hours are
limited: keep the job sweeper (step 5a) hourly, since calling it every 5 minutes would
keep the database awake. Check the provider's current plan. `DB_MAX_CONNS` defaults to 5
here, since free plans allow few connections.

Cloud Run still needs billing enabled on the Google Cloud project, but at this scale it
should not charge. Set the budget alert in step 8 anyway.

## 1. Test the migrations on an empty database (5 min, recommended)

Production starts empty, so every migration runs from scratch. Prove that works first:

```sh
docker run --rm -d --name pg-test -p 5433:5432 -e POSTGRES_PASSWORD=pw postgres:17-alpine
sleep 5
docker run --rm -v "$PWD/internal/db/migrations:/db/migrations" \
  -e DATABASE_URL='postgres://postgres:pw@host.docker.internal:5433/postgres?sslmode=disable' \
  ghcr.io/amacneil/dbmate:2 --migrations-dir /db/migrations --no-dump-schema migrate
docker stop pg-test
```

(On Linux use `--network host` and `localhost:5433` instead of `host.docker.internal`.)
Any error here must be fixed before deploying.

## 2. Create the infrastructure (about 20 min, mostly waiting)

```sh
export PROJECT_ID=your-gcp-project-id
export FIREBASE_SA_FILE=./firebase-sa.json
deploy/gcp/setup.sh
```

It asks for the Firebase Web API key (hidden input), then creates the private
network, database, secrets, service accounts, registries, GitHub trust, and the
Cloud Run service with its Redis sidecar. Re-running is safe and keeps the API
version that's currently deployed. As written this creates Cloud SQL, which bills; for the
free VM add `DB_MODE=vm` (see "Cheapest option" above). Optional overrides:

| Variable | Default | Meaning |
|---|---|---|
| `REGION` | `us-west1` | Where everything runs |
| `DB_MODE` | `cloudsql` | Where Postgres lives: `cloudsql`, `vm` or `external` |
| `DB_ZONE` | `REGION-b` | Zone of the VM, `DB_MODE=vm` only |
| `DB_TIER` | `db-f1-micro` | Database size. The cheapest tier has shared CPU, no uptime guarantee, and 25 connections total. Move up with `gcloud sql instances patch perseus-db --tier=db-g1-small` |
| `DB_MAX_CONNS` | `8` | Connections the API may open. A deploy briefly runs two versions, so keep 2 x this under the tier's limit |
| `MIN_INSTANCES` | `0` | `0` = free when idle, but the first request after a quiet spell takes a few seconds. `1` keeps one warm (about $18 a month more) |

When it finishes, **delete `firebase-sa.json`** from your machine. It now lives
only in Secret Manager.

## 3. Tell GitHub about it

The script prints four `gh variable set ...` commands. Run them. They're
identifiers, not secrets: project, region, the Workload Identity provider, and the
deployer account.

## 4. Protect `main` before anything else

Deploys are manual, so a merge to `main` does not by itself change production. Still, in GitHub go to Settings > Branches
and add a rule for `main`: require a pull request and require the `Test` check (the job in the `Go` workflow).
Without this, anyone with push access can put unreviewed code on `main`, which the next manual deploy would ship.

## 5. Deploy

Merge the PRs, or run **Actions > Deploy > Run workflow** on `main`. It builds both
images, runs migrations as a Cloud Run Job, deploys, and smoke-tests `/health`.
From then on, deploy by running the workflow again; merges do not deploy by themselves.

## 5a. Background jobs: Cloud Tasks and Cloud Scheduler

Summary scoring runs inside `POST /internal/jobs/run`. Create the queue and the
sweeper once. These commands are not in `setup.sh`.

```sh
export REGION=us-west1
export PROJECT_ID=your-gcp-project-id
export SERVICE_URL="$(gcloud run services describe perseus-api --region $REGION --format='value(status.url)')"
export JOBS_SA=perseus-jobs@${PROJECT_ID}.iam.gserviceaccount.com

gcloud services enable cloudtasks.googleapis.com cloudscheduler.googleapis.com

# The identity whose OIDC token the endpoint accepts.
gcloud iam service-accounts create perseus-jobs --display-name "Perseus job runner"
gcloud run services add-iam-policy-binding perseus-api --region $REGION \
  --member serviceAccount:$JOBS_SA --role roles/run.invoker

# Queue: one run at a time, so two instances don't both start the same work.
gcloud tasks queues create perseus-jobs --location $REGION \
  --max-concurrent-dispatches=2 --max-dispatches-per-second=1 --max-attempts=5

# The API's runtime service account creates tasks and may act as $JOBS_SA.
export API_SA=$(gcloud run services describe perseus-api --region $REGION --format='value(spec.template.spec.serviceAccountName)')
gcloud projects add-iam-policy-binding $PROJECT_ID \
  --member serviceAccount:$API_SA --role roles/cloudtasks.enqueuer
gcloud iam service-accounts add-iam-policy-binding $JOBS_SA \
  --member serviceAccount:$API_SA --role roles/iam.serviceAccountUser

# Sweeper, hourly. A backup only: Cloud Tasks triggers each job when it is enqueued.
# This catches jobs whose trigger failed or whose instance died mid-run.
gcloud scheduler jobs create http perseus-jobs-sweeper --location $REGION \
  --schedule "0 * * * *" --http-method POST \
  --uri "$SERVICE_URL/internal/jobs/run" \
  --oidc-service-account-email $JOBS_SA --oidc-token-audience "$SERVICE_URL"

# Configure the API (request timeout must stay at 300s, the default).
gcloud run services update perseus-api --region $REGION --timeout 300 \
  --update-env-vars "JOBS_DISPATCHER=cloudtasks,JOBS_URL=$SERVICE_URL/internal/jobs/run,JOBS_QUEUE=projects/$PROJECT_ID/locations/$REGION/queues/perseus-jobs,JOBS_SERVICE_ACCOUNT=$JOBS_SA,JOBS_AUDIENCE=$SERVICE_URL,JOBS_RUN_BUDGET=4m"
```

| Variable | Meaning |
|---|---|
| `JOBS_DISPATCHER` | `cloudtasks` in production, `http` for local dev, empty to disable |
| `JOBS_URL` | Full URL of `/internal/jobs/run` |
| `JOBS_QUEUE` | `projects/<p>/locations/<r>/queues/<q>` |
| `JOBS_SERVICE_ACCOUNT` | Service account the OIDC token is minted for and the endpoint accepts |
| `JOBS_AUDIENCE` | Defaults to the origin of `JOBS_URL`; must equal the audience used above |
| `JOBS_RUN_BUDGET` | Per-run time, default `4m`, at most `4m30s` |
| `JOBS_LOCAL_TOKEN` | Dev only. Refused when `APP_ENV=production` |

Verify: upload a session, then `gcloud tasks queues describe perseus-jobs
--location $REGION` and the Cloud Run logs for `/internal/jobs/run`. A call
without a valid token must return 404. Cloud Scheduler can be run on demand with
`gcloud scheduler jobs run perseus-jobs-sweeper --location $REGION`.

## 6. Verify (and prove the security basics)

```sh
URL=$(gcloud run services describe perseus-api --region us-west1 --format='value(status.url)')
deploy/gcp/verify.sh "$URL"
```

It checks that `/health` is OK, protected routes reject missing and fake tokens, and
that a caller **cannot dodge the rate limit by faking `X-Forwarded-For`**. All four
lines must say `PASS`. That last check matters: it confirms Cloud Run's header
behavior matches what the limiter assumes (see "Known gaps").

### What `/health` checks

It reads from the database, asks Firebase Auth to look up a user, and pings Redis. If
all three work it returns 200, and otherwise 503 with the failing one marked:

```json
{"status":"unavailable","checks":{"auth":"ok","database":"unavailable","redis":"ok"}}
```

The reason is in the logs: search for `health check failed`. The endpoint is public, so it never
returns the reason, and it reuses an answer for 5 seconds.

Point uptime monitoring at it, but **not a Cloud Run liveness probe**: that would restart a
working server because Firebase or the database had a bad minute. The service has no
liveness probe today; Cloud Run's default startup probe only checks that the port is open.

## 7. Point the app at it

In the Orion repo's `config/dev.json` (and the TestFlight build's defines), set
`API_BASE_URL` to the Cloud Run URL, with no trailing slash. It's HTTPS, which iOS requires.

## 8. Set a budget alert (2 min)

```sh
gcloud billing accounts list    # copy the ACCOUNT_ID
gcloud billing budgets create --billing-account=ACCOUNT_ID \
  --display-name="perseus" --budget-amount=75USD \
  --threshold-rule=percent=0.5 --threshold-rule=percent=1.0
```

## Day to day

| Task | How |
|---|---|
| Deploy | Actions > Deploy > Run workflow, on `main`. |
| Roll back | `gcloud run revisions list --service perseus-api --region us-west1`, then `gcloud run services update-traffic perseus-api --region us-west1 --to-revisions=REVISION=100` (instant; the database isn't rolled back, so keep migrations additive) |
| Logs | Cloud Console > Cloud Run > perseus-api > Logs. Commands and database logs: "Logs" below |
| Scale limits | **Keep `--max-instances=1`** while Redis is a sidecar. To go beyond one instance, follow "Scaling up" below first. |
| Bigger database | `gcloud sql instances patch perseus-db --tier=db-g1-small` (restarts the database for a minute or so). Raise `DB_MAX_CONNS` afterwards if you like. |
| Change a secret | `printf '%s' NEW \| gcloud secrets versions add NAME --data-file=-`, then `gcloud run services update perseus-api --region us-west1 --update-env-vars=ROTATED=$(date +%s)` to start a new revision |
| Rate limit | `--update-env-vars=RATE_LIMIT=300-M` (format: `count-S/M/H`) |
| Address of session links | Set the repository variable `LINK_BASE_URL` and deploy. It defaults to `https://<project>.web.app`; keep the old address working for links already sent |
| Restore the DB | With `DB_MODE=vm`, see "Cheapest option" above. Cloud SQL keeps 7 daily backups plus point-in-time recovery. Console > SQL > perseus-db > Backups |

## Logs

**API.** Cloud Run sends everything the API prints to Cloud Logging; there is nothing to
set up. Each entry carries a `severity`, so the console's severity filter works.

```sh
gcloud run services logs read perseus-api --region us-west1 --limit 100

# errors only
gcloud logging read 'resource.type="cloud_run_revision" AND resource.labels.service_name="perseus-api" AND severity>=ERROR' --limit 50
```

**Database, with `DB_MODE=vm`.** These stay on the VM and are not sent to Cloud Logging. They
hold errors, failed logins, restarts and queries slower than 1 second (bound values left out).

```sh
gcloud compute ssh perseus-db --zone us-west1-b --tunnel-through-iap
sudo tail -f /var/log/postgresql/postgresql-17-main.log
```

**Database, with Cloud SQL.** Cloud Console > SQL > perseus-db > Logs.

## Monthly cost

Google list prices as published in October 2026 (tier 1 regions such as `us-west1`),
before tax, for a small app with light traffic. Check the
[pricing calculator](https://cloud.google.com/products/calculator) for current numbers.

| Item | Default setup | Notes |
|---|---|---|
| Cloud SQL `db-f1-micro` | **~$7.70** | $0.0105/hour x 730 hours |
| Database storage, 10 GB SSD | ~$1.70 | $0.17 per GB-month; grows automatically |
| Database backups | under ~$1 | $0.08 per GB-month of backup data actually used |
| Cloud Run, scale to zero | **$0 to ~$5** | Free each month: 180,000 vCPU-seconds, 360,000 GiB-seconds, 2M requests. The API plus Redis use 2 vCPU while handling requests, so the free CPU covers roughly 25 hours of busy time. Past that, about $0.18 per busy hour |
| Secret Manager, Artifact Registry, logging, private network | ~$0 | Inside free tiers at this size. The registry is free up to 0.5 GB, then $0.10 per GB; a cleanup policy keeps about the last 10 deploys |
| **Total** | **about $10 to $15 a month** | |

Choices that change it:

* **`DB_MODE=vm`**: removes the three database lines above. Total **about $0 to $5**.
* **`MIN_INSTANCES=1`** (always one warm instance, no cold starts): about **+$18**.
* **`db-g1-small`**: about **$25.55** instead of $7.70 (+$18). Still shared CPU and not covered by Google's uptime guarantee.
* **`db-custom-1-3840`** (dedicated CPU, covered by the SLA): about **$49** (+$41).
* **Shared Redis (Memorystore Basic, 1 GB)** if you ever need more than one instance: about **+$36**.

For comparison, the first version of this design (Memorystore, a dedicated-CPU database,
and one always-on instance) came to roughly $100 a month.

Not included: the Apple Developer account ($99 a year), a domain name, and network
traffic out to the internet beyond Google's free allowance (small for an API of this kind).
`MIN_INSTANCES=0` adds a few seconds of delay to the first request after a quiet period.

## Scaling up

When one instance isn't enough (or you want the database to be sturdier), do this in order:

1. **Give the API a shared Redis.** Either create a Memorystore instance (about $36 a
   month) or use a hosted Redis, then store its connection URL in Secret Manager as
   `perseus-redis-url` and grant the runtime account access.
2. **Point the API at it** and drop the sidecar: in `deploy/gcp/setup.sh`, change the
   `REDIS_URL` setting to a secret reference (`REDIS_URL=perseus-redis-url:latest`) and
   remove the `--container=redis` block and `--depends-on=redis`.
3. **Only then** raise `--max-instances`. Keep (max instances x 2 x `DB_MAX_CONNS`)
   under the database's connection limit, or move up a database tier.

Raising `--max-instances` first would silently weaken rate limiting: each instance would
count on its own.

## Security: what's in place

* The database has **no public IP**. Only the Cloud Run service, inside the private
  network, can reach it, and it refuses unencrypted connections. Cloud Run exposes only the
  API's port, so nothing outside the instance can reach Redis.
* **No credentials in images or GitHub.** Runtime secrets come from Secret Manager,
  readable only by the one runtime account. Deploys use short-lived tokens, and only
  this repo's `main` branch can obtain them.
* The container runs as a non-root user from a pinned base image.
* Rate limiting keys on the proxy-appended client address, not a forgeable header.
* The database password is no longer written to logs (it was before this change).
* Deletion protection, backups and point-in-time recovery are on for the database.

## Known gaps (your call)

* **Not run end to end yet.** Nothing here was executed against a real Google Cloud
  project. Expect to fix a small issue on the first run; steps 1 and 6 are there to catch them.
* **Cloud Run header behavior** is based on community testing, not official docs
  (the last entry of `X-Forwarded-For` is the real client). `verify.sh` tests it for
  you. If it fails, set `TRUSTED_PROXY_HOPS` to 2, redeploy, and re-run it.
* **Redis has no password**, because it's reachable only from inside its own instance.
  Anyone who could run code inside the API container could use it, but they'd already
  hold the API's secrets.
* **Rate limits reset on every restart or deploy**, and a deploy briefly runs the old and
  new version side by side with separate counters. Harmless at this scale.
* **The smallest database** has shared CPU and no uptime guarantee. Fine before launch;
  move to `db-g1-small` or larger when real users depend on it.
* **The Redis sidecar's first start** pulls from Docker Hub through a cache repository in
  your project. If that first deploy fails on the Redis image, re-run the Deploy workflow.
* **One database user** runs both the app and migrations. A separate, restricted
  app user is a good later hardening.
* **`/swagger` is off in production.** `cmd/api/main.go` registers it only when
  `APP_ENV` is not `production`. Run the API locally to browse the docs.
* **Shared IPs share a rate limit** (everyone on one mobile carrier or Wi-Fi). Fine now.
  Per-user limits would need an authenticated key.
* **Firebase Web API key**: in Cloud Console > APIs & Services > Credentials, restrict it
  to the Identity Toolkit API.
* **Single region, no HA database.** An outage in the region is an outage for you. Switch
  Cloud SQL to `--availability-type=REGIONAL` when it matters.
* **A load balancer is not needed** to scale: Cloud Run already balances and autoscales.
  Add a global external load balancer later for Cloud Armor (WAF/DDoS rules) or multi-region.
