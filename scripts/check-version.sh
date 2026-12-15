#!/usr/bin/env bash
# Verifies every place that records the service version agrees with VERSION.
# Usage: scripts/check-version.sh [vX.Y.Z]   (the optional tag is also checked)
# In GitHub Actions on a tag push, the tag is picked up automatically.
set -euo pipefail
cd "$(dirname "$0")/.."

version="$(tr -d '[:space:]' < VERSION)"
semver='^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
fail=0

check() { # name actual
	if [ "$2" != "$version" ]; then
		echo "MISMATCH: $1 is '$2', VERSION is '$version'" >&2
		fail=1
	fi
}

if ! [[ "$version" =~ $semver ]]; then
	echo "VERSION '$version' is not semantic (expected X.Y.Z or X.Y.Z-rc.1)" >&2
	exit 1
fi

check "cmd/api/main.go @version" "$(sed -nE 's|^// @version[[:space:]]+(.*)$|\1|p' cmd/api/main.go | head -1)"
check "docs/docs.go Version"      "$(sed -nE 's|^[[:space:]]*Version:[[:space:]]*"([^"]*)".*|\1|p' docs/docs.go | head -1)"
check "docs/swagger.json info.version" "$(jq -r '.info.version' docs/swagger.json)"
check "docs/swagger.yaml info.version" "$(sed -nE 's|^  version: "?([^"]*)"?$|\1|p' docs/swagger.yaml | head -1)"

tag="${1:-}"
if [ -z "$tag" ] && [ "${GITHUB_REF_TYPE:-}" = "tag" ]; then tag="${GITHUB_REF_NAME:-}"; fi
if [ -n "$tag" ]; then check "git tag" "${tag#v}"; fi

if [ "$fail" -ne 0 ]; then
	echo "Fix with: make set-version V=$version   (regenerates swagger docs)" >&2
	exit 1
fi
echo "All versions in sync: $version"
