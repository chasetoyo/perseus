#!/usr/bin/env bash
# Sets the service version everywhere: VERSION, the swagger annotation, and the
# generated docs. Usage: scripts/set-version.sh 1.2.3
set -euo pipefail
cd "$(dirname "$0")/.."

new="${1:-}"
new="${new#v}"
if ! [[ "$new" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
	echo "usage: $0 X.Y.Z   (got '${1:-}')" >&2
	exit 1
fi

printf '%s\n' "$new" > VERSION
sed -E "s|^(// @version[[:space:]]+).*|\1$new|" cmd/api/main.go > cmd/api/main.go.tmp
mv cmd/api/main.go.tmp cmd/api/main.go
make swagger
./scripts/check-version.sh
echo "Next: commit, merge to main, then 'git tag v$new && git push origin v$new' to release."
