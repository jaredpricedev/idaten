# Sign-in tests against a real Keycloak

Needs PostgreSQL, Java 21, Keycloak 26.4 (`KEYCLOAK_HOME` points at the unpacked distribution), Python 3
and the free ports 8180, 9180, 8103 and 9103.

```sh
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=muster PGPASSWORD=…  KEYCLOAK_HOME=~/keycloak-26.4.0
./test/keycloak/e2e.py         # about two minutes
```

The script builds Muster with `GOFIPS140=v1.0.0`, **drops and recreates the database `muster_auth`** (`E2E_DB` to
change), starts Keycloak with a fresh copy of the realm, runs the checks and stops everything it started.
`MUSTER_BIN=/path/muster` tests a binary you built; `E2E_KC_LOG=/path` keeps the Keycloak log.

To run Keycloak by hand: `./test/keycloak/start.sh` (or `-d` for the background). Admin console
<http://localhost:8180>, user `admin`, password `admin-dev-only`. Test users, all with password `muster-dev`:

| User | Client role | Groups |
|---|---|---|
| alice | admin | /platform, /platform/sre |
| bob | | /platform |
| carol | guest | |
| dana | compliance_officer | /cyber |

Point Muster at it with `MUSTER_PUBLIC_URL=http://localhost:8103`,
`MUSTER_OIDC_ISSUER=http://localhost:8180/realms/muster`, `MUSTER_OIDC_CLIENT_SECRET=muster-dev-secret` and
`MUSTER_OIDC_ATTRIBUTE_CLAIMS=clearance`.

`go test ./internal/auth` covers forged tokens, key rotation, provisioning, group sync, revalidation and logout
with a stand-in provider, and needs only PostgreSQL.
