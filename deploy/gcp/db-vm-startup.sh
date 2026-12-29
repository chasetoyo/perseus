#!/usr/bin/env bash
# Startup script for the perseus-db VM (deploy/gcp/setup.sh with DB_MODE=vm).
# Runs as root on every boot, so every step is safe to repeat. Installs Postgres,
# applies the password held in Secret Manager, and schedules a nightly backup.
set -euo pipefail

PG=17
APP_SUBNET=10.10.0.0/24 # perseus-subnet in setup.sh
export DEBIAN_FRONTEND=noninteractive

metadata() {
  curl -fsS -H 'Metadata-Flavor: Google' "http://metadata.google.internal/computeMetadata/v1/$1"
}

# Postgres on 1 GB of RAM needs somewhere to spill during upgrades and big imports.
if [ ! -f /swapfile ]; then
  fallocate -l 1G /swapfile.new
  chmod 600 /swapfile.new
  mkswap /swapfile.new
  mv /swapfile.new /swapfile
fi
grep -q "^/swapfile " /proc/swaps || swapon /swapfile

if ! dpkg -s "postgresql-${PG}" jq unattended-upgrades >/dev/null 2>&1; then
  apt-get update
  apt-get install -y "postgresql-${PG}" jq unattended-upgrades
fi

# Security updates install themselves. A reboot, when one is needed, waits until
# 11:00 UTC, an hour after the backup.
cat >/etc/apt/apt.conf.d/52perseus <<'CONF'
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
Unattended-Upgrade::Automatic-Reboot "true";
Unattended-Upgrade::Automatic-Reboot-Time "11:00";
CONF

# The firewall admits only the app's subnet; pg_hba.conf enforces the same, plus TLS.
cat >"/etc/postgresql/${PG}/main/conf.d/perseus.conf" <<'CONF'
listen_addresses = '*'
ssl = on
max_connections = 30
shared_buffers = 256MB
effective_cache_size = 512MB
# Log slow queries, without their values: those are users' data.
log_min_duration_statement = 1s
log_parameter_max_length = 0
CONF
HBA="/etc/postgresql/${PG}/main/pg_hba.conf"
HBA_LINE="hostssl perseus perseus ${APP_SUBNET} scram-sha-256"
grep -qxF "${HBA_LINE}" "${HBA}" || echo "${HBA_LINE}" >>"${HBA}"
systemctl restart "postgresql@${PG}-main"

# A new service account's access can take a few minutes to apply, hence the retries.
PROJECT_ID="$(metadata project/project-id)"
DB_PASS=""
for _ in $(seq 30); do
  TOKEN="$(metadata instance/service-accounts/default/token | jq -r .access_token)" &&
    DB_PASS="$(curl -fsS -H "Authorization: Bearer ${TOKEN}" \
      "https://secretmanager.googleapis.com/v1/projects/${PROJECT_ID}/secrets/perseus-database-url/versions/latest:access" |
      jq -r .payload.data | base64 -d | sed -E 's#^postgres://perseus:([0-9a-f]+)@.*#\1#')" && break
  sleep 10
done
[[ "${DB_PASS}" =~ ^[0-9a-f]+$ ]] || { echo "perseus-db: could not read the database password" >&2; exit 1; }

# Fed through stdin so the password never shows in the process list.
runuser -u postgres -- psql -v ON_ERROR_STOP=1 -qX <<SQL
SELECT 'CREATE ROLE perseus LOGIN' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'perseus') \gexec
ALTER ROLE perseus PASSWORD '${DB_PASS}';
SELECT 'CREATE DATABASE perseus OWNER perseus' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'perseus') \gexec
SQL
unset DB_PASS

cat >/usr/local/bin/perseus-backup <<'BACKUP'
#!/usr/bin/env bash
# Dumps the database and uploads it. The VM may add backups but not read, replace
# or delete them, so a compromised VM can't destroy the history.
set -euo pipefail
metadata() {
  curl -fsS -H 'Metadata-Flavor: Google' "http://metadata.google.internal/computeMetadata/v1/$1"
}
DUMP="$(mktemp /var/tmp/perseus-XXXXXX)"
trap 'rm -f "${DUMP}"' EXIT
runuser -u postgres -- pg_dump --format=custom --no-owner perseus >"${DUMP}"
pg_restore --list "${DUMP}" >/dev/null
BUCKET="$(metadata instance/attributes/backup-bucket)"
TOKEN="$(metadata instance/service-accounts/default/token | jq -r .access_token)"
curl -fsS --retry 5 -T "${DUMP}" -H "Authorization: Bearer ${TOKEN}" \
  "https://storage.googleapis.com/${BUCKET}/perseus-$(date -u +%Y%m%dT%H%M%SZ).dump"
echo "perseus-backup: uploaded $(stat -c %s "${DUMP}") bytes"
BACKUP
chmod 755 /usr/local/bin/perseus-backup

cat >/etc/systemd/system/perseus-backup.service <<'UNIT'
[Unit]
Description=Back up the Perseus database to Cloud Storage
[Service]
Type=oneshot
ExecStart=/usr/local/bin/perseus-backup
UNIT
cat >/etc/systemd/system/perseus-backup.timer <<'UNIT'
[Unit]
Description=Nightly Perseus database backup
[Timer]
OnCalendar=*-*-* 10:00:00 UTC
Persistent=true
[Install]
WantedBy=timers.target
UNIT
systemctl daemon-reload
systemctl enable --now perseus-backup.timer

# setup.sh waits for this line on the serial console.
echo "perseus-db: ready"
