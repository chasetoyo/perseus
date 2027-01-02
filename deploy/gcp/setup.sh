#!/usr/bin/env bash
# One-time Google Cloud setup for Perseus: private network, Postgres, Secret
# Manager, Artifact Registry, keyless GitHub deploys, and the Cloud Run service
# (the API plus a Redis sidecar). Safe to re-run: every step skips what already
# exists, and a re-run keeps whatever API image is currently deployed.
#
#   PROJECT_ID=my-project FIREBASE_SA_FILE=./firebase-sa.json deploy/gcp/setup.sh
#
# DB_MODE picks where Postgres lives:
#   cloudsql  (default) Cloud SQL on a private network. About $10 a month.
#   vm        Postgres on a free-tier e2-micro VM on the same private network, with
#             nightly backups to Cloud Storage. About $0 to $4 a month, but you
#             run it: no failover, and a lost disk loses up to a day.
#   external  A Postgres you host elsewhere (Neon, Supabase, ...), reached over
#             the internet with TLS. No Cloud SQL and no private network, so the
#             database costs whatever that provider charges (nothing, on a free
#             plan). You are asked for its connection string.
#
# Walkthrough, costs and what each piece is for: docs/deploy-gcp.md
set -euo pipefail

: "${PROJECT_ID:?Set PROJECT_ID to your Google Cloud project ID}"
: "${FIREBASE_SA_FILE:?Set FIREBASE_SA_FILE to the Firebase service-account JSON path}"
REGION="${REGION:-us-west1}"
DB_MODE="${DB_MODE:-cloudsql}"
case "${DB_MODE}" in
  cloudsql | vm | external) ;;
  *) echo "DB_MODE must be cloudsql, vm or external, not '${DB_MODE}'" >&2; exit 1 ;;
esac
# DB_MODE=vm only. Zone b exists in all three free-tier regions.
DB_ZONE="${DB_ZONE:-${REGION}-b}"
DB_VM_IP=10.10.0.10
BACKUP_BUCKET="${PROJECT_ID}-perseus-db-backups"
if [ "${DB_MODE}" = vm ]; then
  case "${REGION}" in
    us-west1 | us-central1 | us-east1) ;;
    *) echo "Warning: the free e2-micro VM is not offered in ${REGION}; this one will be billed." >&2 ;;
  esac
fi
GITHUB_REPO="${GITHUB_REPO:-chasetoyo/perseus}"
# Cheapest tier. Shared CPU, no SLA, and only 25 connections in total. Fine before
# launch; upgrade with: gcloud sql instances patch perseus-db --tier=db-g1-small
DB_TIER="${DB_TIER:-db-f1-micro}"
# Pool size per API instance. A deploy briefly runs the old and new revision side
# by side, so 2 x DB_MAX_CONNS must stay under the database's connection limit.
# An external free-plan database allows fewer connections than that, so it
# defaults lower.
if [ "${DB_MODE}" = external ]; then DB_MAX_CONNS="${DB_MAX_CONNS:-5}"; else DB_MAX_CONNS="${DB_MAX_CONNS:-8}"; fi
# 0 = scale to zero when idle (cheapest, first request after a quiet spell is slow).
# 1 = always one warm instance (about $18 a month more).
MIN_INSTANCES="${MIN_INSTANCES:-0}"
# Redis runs inside each instance as a sidecar, so it is NOT shared between
# instances. The service therefore stays at exactly one instance. Do not raise this
# without first moving Redis to a shared server (docs/deploy-gcp.md, "Scaling up").
MAX_INSTANCES=1
REDIS_IMAGE="${REGION}-docker.pkg.dev/${PROJECT_ID}/dockerhub/library/redis:7.4-alpine"

[ -f "${FIREBASE_SA_FILE}" ] || { echo "No such file: ${FIREBASE_SA_FILE}" >&2; exit 1; }

gcloud config set project "${PROJECT_ID}" >/dev/null
PROJECT_NUMBER="$(gcloud projects describe "${PROJECT_ID}" --format='value(projectNumber)')"
RUN_SA="perseus-run@${PROJECT_ID}.iam.gserviceaccount.com"
DEPLOYER_SA="perseus-deployer@${PROJECT_ID}.iam.gserviceaccount.com"
REPO="${REGION}-docker.pkg.dev/${PROJECT_ID}/perseus"

step() { printf '\n==> %s\n' "$*"; }

# put_secret NAME: create the secret or add a new version, value read from stdin.
put_secret() {
  if gcloud secrets describe "$1" >/dev/null 2>&1; then
    gcloud secrets versions add "$1" --data-file=- >/dev/null
  else
    gcloud secrets create "$1" --replication-policy=automatic --data-file=- >/dev/null
  fi
}

step "Enabling APIs"
gcloud services enable \
  run.googleapis.com \
  secretmanager.googleapis.com artifactregistry.googleapis.com \
  iamcredentials.googleapis.com sts.googleapis.com \
  cloudresourcemanager.googleapis.com
if [ "${DB_MODE}" = cloudsql ]; then
  gcloud services enable sqladmin.googleapis.com compute.googleapis.com servicenetworking.googleapis.com
elif [ "${DB_MODE}" = vm ]; then
  gcloud services enable compute.googleapis.com iap.googleapis.com storage.googleapis.com
fi

if [ "${DB_MODE}" != external ]; then
  step "Private network"
  gcloud compute networks describe perseus-vpc >/dev/null 2>&1 ||
    gcloud compute networks create perseus-vpc --subnet-mode=custom
  gcloud compute networks subnets describe perseus-subnet --region="${REGION}" >/dev/null 2>&1 ||
    gcloud compute networks subnets create perseus-subnet \
      --network=perseus-vpc --region="${REGION}" --range=10.10.0.0/24 \
      --enable-private-ip-google-access
fi

if [ "${DB_MODE}" = cloudsql ]; then
  # Address block Google uses to attach managed services (Cloud SQL) to our network.
  gcloud compute addresses describe perseus-managed-services --global >/dev/null 2>&1 ||
    gcloud compute addresses create perseus-managed-services \
      --global --purpose=VPC_PEERING --prefix-length=20 --network=perseus-vpc
  gcloud services vpc-peerings connect \
    --service=servicenetworking.googleapis.com \
    --ranges=perseus-managed-services --network=perseus-vpc >/dev/null 2>&1 ||
    echo "(vpc peering already connected)"

  step "Cloud SQL Postgres (private IP only, encrypted connections only, daily backups)"
  if ! gcloud sql instances describe perseus-db >/dev/null 2>&1; then
    gcloud sql instances create perseus-db \
      --database-version=POSTGRES_17 --edition=ENTERPRISE --tier="${DB_TIER}" \
      --region="${REGION}" --availability-type=ZONAL \
      --network="projects/${PROJECT_ID}/global/networks/perseus-vpc" --no-assign-ip \
      --ssl-mode=ENCRYPTED_ONLY \
      --storage-type=SSD --storage-size=10GB --storage-auto-increase \
      --backup-start-time=10:00 --enable-point-in-time-recovery --retained-backups-count=7 \
      --deletion-protection
  fi
  gcloud sql databases describe perseus --instance=perseus-db >/dev/null 2>&1 ||
    gcloud sql databases create perseus --instance=perseus-db
  DB_IP="$(gcloud sql instances describe perseus-db --format='value(ipAddresses[0].ipAddress)')"
  if ! gcloud secrets describe perseus-database-url >/dev/null 2>&1; then
    # Hex only, so the password is safe inside a URL. It goes straight into Secret
    # Manager and is never printed or written to a file.
    DB_PASS="$(openssl rand -hex 24)"
    gcloud sql users create perseus --instance=perseus-db --password="${DB_PASS}"
    printf 'postgres://perseus:%s@%s:5432/perseus?sslmode=require' "${DB_PASS}" "${DB_IP}" |
      put_secret perseus-database-url
    unset DB_PASS
  fi
elif [ "${DB_MODE}" = vm ]; then
  step "Firewall (Postgres from the app's subnet only; SSH only through Google's IAP)"
  gcloud compute firewall-rules describe perseus-db-postgres >/dev/null 2>&1 ||
    gcloud compute firewall-rules create perseus-db-postgres --network=perseus-vpc \
      --allow=tcp:5432 --source-ranges=10.10.0.0/24 --target-tags=perseus-db
  gcloud compute firewall-rules describe perseus-db-iap-ssh >/dev/null 2>&1 ||
    gcloud compute firewall-rules create perseus-db-iap-ssh --network=perseus-vpc \
      --allow=tcp:22 --source-ranges=35.235.240.0/20 --target-tags=perseus-db

  step "Database secret"
  if ! gcloud secrets describe perseus-database-url >/dev/null 2>&1; then
    # Hex only: safe inside a URL, and db-vm-startup.sh relies on it.
    printf 'postgres://perseus:%s@%s:5432/perseus?sslmode=require' "$(openssl rand -hex 24)" "${DB_VM_IP}" |
      put_secret perseus-database-url
  elif [[ "$(gcloud secrets versions access latest --secret=perseus-database-url)" != *"@${DB_VM_IP}:5432/"* ]]; then
    echo "perseus-database-url points at a different database. Move the data first, then" >&2
    echo "delete that secret and re-run (docs/deploy-gcp.md, \"Postgres on a free VM\")." >&2
    exit 1
  fi

  step "Backup bucket (private, backups kept 30 days)"
  if ! gcloud storage buckets describe "gs://${BACKUP_BUCKET}" >/dev/null 2>&1; then
    gcloud storage buckets create "gs://${BACKUP_BUCKET}" --location="${REGION}" \
      --uniform-bucket-level-access --public-access-prevention --soft-delete-duration=0
  fi
  LIFECYCLE="$(mktemp)"
  echo '{"rule":[{"action":{"type":"Delete"},"condition":{"age":30}}]}' >"${LIFECYCLE}"
  gcloud storage buckets update "gs://${BACKUP_BUCKET}" --lifecycle-file="${LIFECYCLE}"
  rm -f "${LIFECYCLE}"

  step "Database VM identity (reads its own password, adds backups, nothing else)"
  DB_SA="perseus-db@${PROJECT_ID}.iam.gserviceaccount.com"
  gcloud iam service-accounts describe "${DB_SA}" >/dev/null 2>&1 ||
    gcloud iam service-accounts create perseus-db --display-name="Perseus database VM"
  gcloud secrets add-iam-policy-binding perseus-database-url \
    --member="serviceAccount:${DB_SA}" --role=roles/secretmanager.secretAccessor >/dev/null
  gcloud storage buckets add-iam-policy-binding "gs://${BACKUP_BUCKET}" \
    --member="serviceAccount:${DB_SA}" --role=roles/storage.objectCreator >/dev/null

  step "Postgres VM (e2-micro, 30 GB standard disk)"
  STARTUP="$(dirname "$0")/db-vm-startup.sh"
  gcloud compute addresses describe perseus-db-ip --region="${REGION}" >/dev/null 2>&1 ||
    gcloud compute addresses create perseus-db-ip --region="${REGION}" \
      --subnet=perseus-subnet --addresses="${DB_VM_IP}"
  if gcloud compute instances describe perseus-db --zone="${DB_ZONE}" >/dev/null 2>&1; then
    # Takes effect on the VM's next boot.
    gcloud compute instances add-metadata perseus-db --zone="${DB_ZONE}" \
      --metadata-from-file=startup-script="${STARTUP}"
  else
    # The external IP is for outbound package updates; the firewall lets nothing in
    # on it. Cloud NAT would avoid it but costs more than the VM.
    gcloud compute instances create perseus-db --zone="${DB_ZONE}" \
      --machine-type=e2-micro --image-family=debian-13 --image-project=debian-cloud \
      --boot-disk-size=30GB --boot-disk-type=pd-standard --no-boot-disk-auto-delete \
      --subnet=perseus-subnet --private-network-ip="${DB_VM_IP}" --tags=perseus-db \
      --service-account="${DB_SA}" --scopes=cloud-platform --deletion-protection \
      --metadata=backup-bucket="${BACKUP_BUCKET}" \
      --metadata-from-file=startup-script="${STARTUP}"
    echo "Waiting for Postgres to install (usually a few minutes)..."
    for i in $(seq 60); do
      SERIAL="$(gcloud compute instances get-serial-port-output perseus-db --zone="${DB_ZONE}" 2>/dev/null || true)"
      case "${SERIAL}" in *"perseus-db: ready"*) break ;; esac
      if [ "${i}" = 60 ]; then
        echo "Postgres is not ready after 15 minutes. See what failed with:" >&2
        echo "  gcloud compute instances get-serial-port-output perseus-db --zone=${DB_ZONE}" >&2
        exit 1
      fi
      sleep 15
    done
  fi
else
  step "External Postgres (connection string goes straight into Secret Manager)"
  if ! gcloud secrets describe perseus-database-url >/dev/null 2>&1; then
    if [ -z "${DATABASE_URL:-}" ]; then
      echo "Use the DIRECT connection string, not a pooled one: pooled endpoints in"
      echo "transaction mode break prepared statements. It must end in ?sslmode=require."
      read -r -s -p "Postgres connection string (input hidden): " DATABASE_URL
      echo
    fi
    case "${DATABASE_URL}" in
      postgres://* | postgresql://*) ;;
      *) echo "That does not look like a postgres:// connection string." >&2; exit 1 ;;
    esac
    case "${DATABASE_URL}" in
      *sslmode=require* | *sslmode=verify-full*) ;;
      *) echo "The connection string must include sslmode=require: it crosses the internet." >&2; exit 1 ;;
    esac
    printf '%s' "${DATABASE_URL}" | put_secret perseus-database-url
    unset DATABASE_URL
  else
    echo "(perseus-database-url already exists; to change it: printf '%s' NEW | gcloud secrets versions add perseus-database-url --data-file=-)"
  fi
fi

step "Firebase secrets"
put_secret perseus-firebase-sa <"${FIREBASE_SA_FILE}"
if ! gcloud secrets describe perseus-firebase-api-key >/dev/null 2>&1; then
  if [ -z "${FIREBASE_API_KEY:-}" ]; then
    read -r -s -p "Firebase Web API key (input hidden): " FIREBASE_API_KEY
    echo
  fi
  printf '%s' "${FIREBASE_API_KEY}" | put_secret perseus-firebase-api-key
  unset FIREBASE_API_KEY
fi

step "Service accounts"
gcloud iam service-accounts describe "${RUN_SA}" >/dev/null 2>&1 ||
  gcloud iam service-accounts create perseus-run --display-name="Perseus runtime"
gcloud iam service-accounts describe "${DEPLOYER_SA}" >/dev/null 2>&1 ||
  gcloud iam service-accounts create perseus-deployer --display-name="Perseus GitHub deployer"
# The runtime account gets read access to these four secrets and nothing else.
for s in perseus-database-url perseus-firebase-sa perseus-firebase-api-key; do
  gcloud secrets add-iam-policy-binding "${s}" \
    --member="serviceAccount:${RUN_SA}" --role=roles/secretmanager.secretAccessor >/dev/null
done

step "Artifact Registry (private; old images are deleted to stay in the free tier)"
gcloud artifacts repositories describe perseus --location="${REGION}" >/dev/null 2>&1 ||
  gcloud artifacts repositories create perseus \
    --repository-format=docker --location="${REGION}" \
    --description="Perseus container images"
# A deploy pushes 1 version per image (the build skips the provenance attestation),
# so keeping 10 is the last 10 deploys. Immutable tags would block the deletes.
gcloud artifacts repositories set-cleanup-policies perseus --location="${REGION}" \
  --policy="$(dirname "$0")/registry-cleanup.json" --no-dry-run >/dev/null
# A cached copy of Docker Hub, so the Redis sidecar is pulled through our own
# registry instead of anonymously from Docker Hub (which rate-limits shared IPs).
gcloud artifacts repositories describe dockerhub --location="${REGION}" >/dev/null 2>&1 ||
  gcloud artifacts repositories create dockerhub \
    --repository-format=docker --location="${REGION}" \
    --mode=remote-repository --remote-docker-repo=docker-hub \
    --description="Docker Hub cache (Redis sidecar)"

step "Keyless GitHub deploys (Workload Identity Federation)"
gcloud iam workload-identity-pools describe github --location=global >/dev/null 2>&1 ||
  gcloud iam workload-identity-pools create github --location=global --display-name="GitHub Actions"
# Only ${GITHUB_REPO} on its main branch can use this provider.
gcloud iam workload-identity-pools providers describe perseus-repo \
  --location=global --workload-identity-pool=github >/dev/null 2>&1 ||
  gcloud iam workload-identity-pools providers create-oidc perseus-repo \
    --location=global --workload-identity-pool=github \
    --issuer-uri="https://token.actions.githubusercontent.com" \
    --attribute-mapping="google.subject=assertion.sub,attribute.repository=assertion.repository,attribute.ref=assertion.ref" \
    --attribute-condition="assertion.repository=='${GITHUB_REPO}' && assertion.ref=='refs/heads/main'"
POOL="projects/${PROJECT_NUMBER}/locations/global/workloadIdentityPools/github"
gcloud iam service-accounts add-iam-policy-binding "${DEPLOYER_SA}" \
  --role=roles/iam.workloadIdentityUser \
  --member="principalSet://iam.googleapis.com/${POOL}/attribute.repository/${GITHUB_REPO}" >/dev/null
# What the deployer may do: roll out Cloud Run, push images, act as the runtime account.
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:${DEPLOYER_SA}" --role=roles/run.developer >/dev/null
gcloud artifacts repositories add-iam-policy-binding perseus --location="${REGION}" \
  --member="serviceAccount:${DEPLOYER_SA}" --role=roles/artifactregistry.writer >/dev/null
# Rolling out a revision also checks read access to the Redis sidecar's image.
gcloud artifacts repositories add-iam-policy-binding dockerhub --location="${REGION}" \
  --member="serviceAccount:${DEPLOYER_SA}" --role=roles/artifactregistry.reader >/dev/null
gcloud iam service-accounts add-iam-policy-binding "${RUN_SA}" \
  --member="serviceAccount:${DEPLOYER_SA}" --role=roles/iam.serviceAccountUser >/dev/null

step "Cloud Run service: API container + Redis sidecar"
# The real API image arrives from GitHub Actions. This sets everything else:
# secrets, private network access, scaling limits and settings. On a first run the
# API container is Google's placeholder; on a re-run it keeps the current image.
API_IMAGE="$(gcloud run services describe perseus-api --region="${REGION}" \
  --format='value(spec.template.spec.containers[0].image)' 2>/dev/null || true)"
API_IMAGE="${API_IMAGE:-us-docker.pkg.dev/cloudrun/container/hello}"

# Service-level flags come first; flags after each --container apply to that container.
# Both containers share localhost, so the API reaches Redis at localhost:6379. Redis
# binds 0.0.0.0 because the startup probe cannot reach a loopback-only listener; Cloud
# Run exposes only the API's port outside the instance. Redis keeps nothing on disk, and is capped at 128 MB.
# Cloud SQL and the database VM are on the private network. An external database is reached over
# the internet, so the service stays off the VPC. ${NETWORK_FLAGS[@]+...} keeps an
# empty array from tripping `set -u` on bash 3.2 (the macOS default).
NETWORK_FLAGS=()
if [ "${DB_MODE}" != external ]; then
  NETWORK_FLAGS=(--network=perseus-vpc --subnet=perseus-subnet --vpc-egress=private-ranges-only)
fi
gcloud run deploy perseus-api \
  --region="${REGION}" \
  --service-account="${RUN_SA}" \
  ${NETWORK_FLAGS[@]+"${NETWORK_FLAGS[@]}"} \
  --allow-unauthenticated \
  --min-instances="${MIN_INSTANCES}" --max-instances="${MAX_INSTANCES}" \
  --concurrency=80 \
  --container=api --image="${API_IMAGE}" --port=8080 --cpu=1 --memory=512Mi \
  --depends-on=redis \
  --set-env-vars="APP_ENV=production,SERVICE_NAME=perseus,RATE_LIMIT=100-M,TRUSTED_PROXY_HOPS=1,LINK_BASE_URL=${LINK_BASE_URL:-https://${PROJECT_ID}.web.app},DB_MAX_CONNS=${DB_MAX_CONNS},REDIS_URL=redis://localhost:6379,FIREBASE_SERVICE_ACCOUNT=/secrets/firebase/service-account.json" \
  --set-secrets="DATABASE_URL=perseus-database-url:latest,FIREBASE_API_KEY=perseus-firebase-api-key:latest,/secrets/firebase/service-account.json=perseus-firebase-sa:latest" \
  --container=redis --image="${REDIS_IMAGE}" --cpu=1 --memory=256Mi \
  --startup-probe=tcpSocket.port=6379 \
  --args=redis-server,--bind,0.0.0.0,--maxmemory,128mb,--maxmemory-policy,volatile-lru,--appendonly,no,--save,900,1000000

EXTERNAL_NOTE=""
if [ "${DB_MODE}" = external ]; then
  EXTERNAL_NOTE="
ALSO REQUIRED, because the database is external: tell the deploy workflow not to
use the private network (without it the migration job cannot start):

  gh variable set GCP_EXTERNAL_DB --repo ${GITHUB_REPO} --body \"true\"
"
fi

step "Done. Set these GitHub repository variables (Settings > Secrets and variables > Actions > Variables):"
cat <<EOF

  GCP_PROJECT_ID    = ${PROJECT_ID}
  GCP_REGION        = ${REGION}
  GCP_WIF_PROVIDER  = ${POOL}/providers/perseus-repo
  GCP_DEPLOYER_SA   = ${DEPLOYER_SA}

Or, with the GitHub CLI:

  gh variable set GCP_PROJECT_ID   --repo ${GITHUB_REPO} --body "${PROJECT_ID}"
  gh variable set GCP_REGION       --repo ${GITHUB_REPO} --body "${REGION}"
  gh variable set GCP_WIF_PROVIDER --repo ${GITHUB_REPO} --body "${POOL}/providers/perseus-repo"
  gh variable set GCP_DEPLOYER_SA  --repo ${GITHUB_REPO} --body "${DEPLOYER_SA}"

Then run the Deploy workflow from the Actions tab. Image registry: ${REPO}
EOF
printf '%s' "${EXTERNAL_NOTE}"
