# Deploying Perseus to Google Cloud

Runbook for the production deploy: Cloud Run (API), Cloud SQL (Postgres),
Memorystore (Redis, used for rate limiting and summary locks), Secret Manager,
and GitHub Actions for deploys. The telemetry worker and EMQX are **not**
deployed; the API doesn't depend on them.

```
 phone app --HTTPS--> Cloud Run: perseus-api (1-3 instances, autoscaled)
                         |  private VPC only (no public IPs below this line)
                         +--> Cloud SQL Postgres 17   (private IP, TLS required)
                         +--> Memorystore Redis 7.2   (private IP, AUTH)
 secrets (DB URL, Redis URL, Firebase key) -> Secret Manager -> injected at runtime
 GitHub Actions --keyless OIDC--> Artifact Registry + Cloud Run (main branch only)
```

No secret is ever in an image, in the repo, or in GitHub. Images are private in
Artifact Registry and tags are immutable.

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
network, database, Redis, secrets, service accounts, registry, GitHub trust, and
the Cloud Run service. Re-running is safe. Optional overrides: `REGION`
(default `us-west1`), `DB_TIER`, `MIN_INSTANCES`, `MAX_INSTANCES`.

When it finishes, **delete `firebase-sa.json`** from your machine. It now lives
only in Secret Manager.

## 3. Tell GitHub about it

The script prints four `gh variable set ...` commands. Run them. They're
identifiers, not secrets: project, region, the Workload Identity provider, and the
deployer account.

## 4. Protect `main` before anything else

A merge to `main` deploys to production, so in GitHub go to Settings > Branches
and add a rule for `main`: require a pull request and require the `Test` check (the job in the `Go` workflow).
Without this, anyone with push access can ship straight to production.

## 5. Deploy

Merge the PRs, or run **Actions > Deploy > Run workflow** on `main`. It builds both
images, runs migrations as a Cloud Run Job, deploys, and smoke-tests `/health`.
From then on every green `main` deploys itself.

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
| Deploy | Merge to `main`. |
| Roll back | `gcloud run revisions list --service perseus-api --region us-west1`, then `gcloud run services update-traffic perseus-api --region us-west1 --to-revisions=REVISION=100` (instant; the database isn't rolled back, so keep migrations additive) |
| Logs | Cloud Console > Cloud Run > perseus-api > Logs |
| Scale limits | `gcloud run services update perseus-api --region us-west1 --max-instances=N`. Keep N x 25 below the database's `max_connections`. |
| Change a secret | `printf '%s' NEW \| gcloud secrets versions add NAME --data-file=-`, then `gcloud run services update perseus-api --region us-west1 --update-env-vars=ROTATED=$(date +%s)` to start a new revision |
| Rate limit | `--update-env-vars=RATE_LIMIT=300-M` (format: `count-S/M/H`) |
| Restore the DB | Cloud SQL keeps 7 daily backups plus point-in-time recovery. Console > SQL > perseus-db > Backups |

## Rough monthly cost

Memorystore Redis 1 GB Basic is about **$36** (Google's list price, $0.049 per GB-hour).
Cloud SQL `db-custom-1-3840` plus storage, and Cloud Run with one always-on
instance, depend on your region and traffic: price them in the
[Google Cloud pricing calculator](https://cloud.google.com/products/calculator)
before committing. `MIN_INSTANCES=0` saves money but adds cold-start delay, made
worse by private-network startup.

## Security: what's in place

* Database and Redis have **no public IP**. Only the Cloud Run service, inside the
  private network, can reach them. The database refuses unencrypted connections.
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
* **Redis is not TLS-encrypted**, only password-protected inside the private network.
  Adding TLS needs the instance's CA certificate wired into the Go client.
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
