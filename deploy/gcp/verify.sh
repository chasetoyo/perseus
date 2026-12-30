#!/usr/bin/env bash
# Post-deploy security checks. Run it from your laptop after the first deploy:
#   deploy/gcp/verify.sh https://perseus-api-xxxxx-uw.a.run.app
# Note: the rate-limit check uses up your IP's quota for about a minute.
set -euo pipefail

URL="${1:?usage: verify.sh https://SERVICE_URL}"
URL="${URL%/}"
LIMIT="${RATE_LIMIT_COUNT:-100}" # must match RATE_LIMIT on the service (default 100-M)
fail=0

check() { # check "description" expected actual
  if [ "$2" = "$3" ]; then echo "PASS  $1"; else echo "FAIL  $1 (expected $2, got $3)"; fail=1; fi
}

code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

check "service and its database, auth and Redis are healthy" 200 "$(code "${URL}/health")"
check "protected route rejects a request with no token" 401 "$(code "${URL}/api/v1/tracks")"
check "protected route rejects a garbage token" 401 \
  "$(code -H 'Authorization: Bearer not-a-real-token' "${URL}/api/v1/tracks")"

# A caller can put anything in X-Forwarded-For, so if the limiter trusted it, every
# request here would look like a different client and would never hit 429.
# /version, because /health is not rate limited.
limited=0
for i in $(seq 1 $((LIMIT + 25))); do
  c="$(code -H "X-Forwarded-For: 198.51.100.$(((i % 250) + 1))" "${URL}/version")"
  if [ "$c" = "429" ]; then limited=1; break; fi
done
check "rate limit cannot be bypassed by spoofing X-Forwarded-For" 1 "${limited}"

exit "${fail}"
