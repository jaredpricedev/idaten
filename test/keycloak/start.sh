#!/usr/bin/env bash
# Starts Keycloak in development mode on 8180 (management 9180) with the realm in realm-dev.json, freshly imported.
#   start.sh            run in the foreground
#   start.sh -d         run in the background, wait until ready, print the pid (stop with: kill <pid>)
# KEYCLOAK_HOME, KC_WORK, REALM_FILE, MUSTER_PUBLIC_URL and MUSTER_BACKCHANNEL_URL override the defaults below.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
src=${KEYCLOAK_HOME:?set KEYCLOAK_HOME to an unpacked Keycloak 26.4}
work=${KC_WORK:-${TMPDIR:-/tmp}/muster-keycloak}

# A private copy, so that imports and the development database never touch the unpacked distribution.
rm -rf "$work"; mkdir -p "$work"
cp -a "$src/." "$work/"
rm -rf "$work/data"; mkdir -p "$work/data/import"
cp "${REALM_FILE:-$here/realm-dev.json}" "$work/data/import/"

export MUSTER_PUBLIC_URL=${MUSTER_PUBLIC_URL:-http://localhost:8103}
export MUSTER_BACKCHANNEL_URL=${MUSTER_BACKCHANNEL_URL:-$MUSTER_PUBLIC_URL/api/v1/auth/oidc/backchannel-logout}
export KC_BOOTSTRAP_ADMIN_USERNAME=${KC_BOOTSTRAP_ADMIN_USERNAME:-admin}
export KC_BOOTSTRAP_ADMIN_PASSWORD=${KC_BOOTSTRAP_ADMIN_PASSWORD:-admin-dev-only}
export JAVA_OPTS_KC_HEAP=${JAVA_OPTS_KC_HEAP:-"-Xms128m -Xmx512m"}
export LIQUIBASE_ANALYTICS_ENABLED=false # no calls home
args=(start-dev --import-realm --http-port=8180 --http-management-port=9180 --health-enabled=true
  --hostname=http://localhost:8180 --hostname-backchannel-dynamic=true)

if [ "${1:-}" != "-d" ]; then exec nice -n 10 "$work/bin/kc.sh" "${args[@]}"; fi
nice -n 10 "$work/bin/kc.sh" "${args[@]}" >"$work/keycloak.log" 2>&1 &
pid=$!
for _ in $(seq 1 180); do
  if curl -fsS --noproxy localhost http://localhost:8180/realms/muster/.well-known/openid-configuration >/dev/null 2>&1; then
    echo "$pid"; exit 0
  fi
  kill -0 "$pid" 2>/dev/null || break
  sleep 1
done
echo "Keycloak did not start; see $work/keycloak.log" >&2
tail -30 "$work/keycloak.log" >&2
kill "$pid" 2>/dev/null || true
exit 1
