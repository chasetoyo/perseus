#!/usr/bin/env bash
# Reads what drivers sent from "Report a problem".
#
#   scripts/problem-reports.sh          the newest 20 reports, without their logs
#   scripts/problem-reports.sh ID       one report with its full log
#
# Reads production over SSH, which needs your own gcloud login. To read another
# database, set DATABASE_URL.
set -euo pipefail

id="${1:-}"
if [ -z "$id" ]; then
	sql="SELECT r.id, to_char(r.created_at, 'YYYY-MM-DD HH24:MI TZ') AS sent,
	            coalesce(p.username, r.user_id::text) AS driver,
	            r.app_version, r.platform, length(r.log) AS log_chars, r.message
	     FROM problem_reports r LEFT JOIN profiles p USING (user_id)
	     ORDER BY r.created_at DESC LIMIT 20"
	flags="-X -x"
elif [[ "$id" =~ ^[0-9a-fA-F-]{36}$ ]]; then
	sql="SELECT concat_ws(E'\n', 'Sent:    ' || r.created_at,
	            'Driver:  ' || coalesce(p.username, r.user_id::text),
	            'App:     ' || r.app_version, 'Phone:   ' || r.platform, '',
	            r.message, '', '--- log ---', r.log)
	     FROM problem_reports r LEFT JOIN profiles p USING (user_id)
	     WHERE r.id = '$id'"
	flags="-X -At"
else
	echo "usage: scripts/problem-reports.sh [report id]" >&2
	exit 1
fi

# The query goes in on stdin, so nothing has to survive quoting through ssh.
if [ -n "${DATABASE_URL:-}" ]; then
	# shellcheck disable=SC2086
	psql "$DATABASE_URL" $flags <<<"$sql"
else
	gcloud compute ssh perseus-db --zone "${ZONE:-us-west1-b}" --tunnel-through-iap \
		--command "sudo -u postgres psql -d perseus $flags" <<<"$sql"
fi
