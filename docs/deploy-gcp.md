# Deploying Perseus to Google Cloud

Runbook for the production deploy: Cloud Run (the API, with a small Redis sidecar
for rate limiting and summary locks), Cloud SQL (Postgres), Secret Manager, and
GitHub Actions for deploys. The telemetry worker and EMQX are **not** deployed; the
API doesn't depend on them.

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
Artifact Registry and tags are immutable.

**Why only one instance:** each instance has its own private Redis, so two instances
would each count rate limits separately and wouldn't share locks. The service is
pinned to one instance so those stay correct. See "Scaling up" before changing that.

## Before you start

* A Google Cloud project with billing on. Use the **same project as your Firebase
  project**; it's the simplest setup.
* `gcloud` and `gh` installed and signed in (`gcloud auth login`, `gh auth login`).
* From Firebase console > Project settings:
  * **Service accounts > Generate new private key** -> save as `firebase-sa.json`.
  * **General > Web API key**.
* Run Terminal commands from the repo root.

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
version that's currently deployed. Optional overrides:

| Variable | Default | Meaning |
|---|---|---|
| `REGION` | `us-west1` | Where everything runs |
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

## 6. Verify (and prove the security basics)

```sh
URL=$(gcloud run services describe perseus-api --region us-west1 --format='value(status.url)')
deploy/gcp/verify.sh "$URL"
```

It checks that `/health` is up, protected routes reject missing and fake tokens, and
that a caller **cannot dodge the rate limit by faking `X-Forwarded-For`**. All four
lines must say `PASS`. That last check matters: it confirms Cloud Run's header
behavior matches what the limiter assumes (see "Known gaps").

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
| Logs | Cloud Console > Cloud Run > perseus-api > Logs |
| Scale limits | **Keep `--max-instances=1`** while Redis is a sidecar. To go beyond one instance, follow "Scaling up" below first. |
| Bigger database | `gcloud sql instances patch perseus-db --tier=db-g1-small` (restarts the database for a minute or so). Raise `DB_MAX_CONNS` afterwards if you like. |
| Change a secret | `printf '%s' NEW \| gcloud secrets versions add NAME --data-file=-`, then `gcloud run services update perseus-api --region us-west1 --update-env-vars=ROTATED=$(date +%s)` to start a new revision |
| Rate limit | `--update-env-vars=RATE_LIMIT=300-M` (format: `count-S/M/H`) |
| Restore the DB | Cloud SQL keeps 7 daily backups plus point-in-time recovery. Console > SQL > perseus-db > Backups |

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
| Secret Manager, Artifact Registry, logging, private network | ~$0 | Inside free tiers at this size. Old images pile up in the registry at $0.10 per GB beyond the first 0.5 GB; delete them now and then |
| **Total** | **about $10 to $15 a month** | |

Choices that change it:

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
  network, can reach it, and it refuses unencrypted connections. Redis listens on
  the instance's loopback only, so nothing outside the instance can reach it.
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
* **`/swagger` is public.** Not a vulnerability, but it documents your API. Remove
  the route in `cmd/api/main.go` if you'd rather not.
* **Shared IPs share a rate limit** (everyone on one mobile carrier or Wi-Fi). Fine now.
  Per-user limits would need an authenticated key.
* **Firebase Web API key**: in Cloud Console > APIs & Services > Credentials, restrict it
  to the Identity Toolkit API.
* **Single region, no HA database.** An outage in the region is an outage for you. Switch
  Cloud SQL to `--availability-type=REGIONAL` when it matters.
* **A load balancer is not needed** to scale: Cloud Run already balances and autoscales.
  Add a global external load balancer later for Cloud Armor (WAF/DDoS rules) or multi-region.
