# Sign-in tests against a real Keycloak

Needs PostgreSQL, Java 21, Keycloak 26.4 (`KEYCLOAK_HOME` points at the unpacked distribution), Python 3
and the free ports 8180, 9180, 8103 and 9103.

```sh
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=idaten PGPASSWORD=…  KEYCLOAK_HOME=~/keycloak-26.4.0
./test/keycloak/e2e.py         # about two minutes
```

The script builds Idaten with `GOFIPS140=v1.0.0`, **drops and recreates the database `idaten_auth`** (`E2E_DB` to
change), starts Keycloak with a fresh copy of the realm, runs the checks and stops everything it started.
`IDATEN_BIN=/path/idaten` tests a binary you built; `E2E_KC_LOG=/path` keeps the Keycloak log.

To run Keycloak by hand: `./test/keycloak/start.sh` (or `-d` for the background). Admin console
<http://localhost:8180>, user `admin`, password `admin-dev-only`. Test users, all with password `idaten-dev`:

| User | Client role | Groups |
|---|---|---|
| alice | admin | /platform, /platform/sre |
| bob | | /platform |
| carol | guest | |
| dana | compliance_officer | /cyber |

Point Idaten at it with `IDATEN_PUBLIC_URL=http://localhost:8103`,
`IDATEN_OIDC_ISSUER=http://localhost:8180/realms/idaten`, `IDATEN_OIDC_CLIENT_SECRET=idaten-dev-secret` and
`IDATEN_OIDC_ATTRIBUTE_CLAIMS=clearance`.

`go test ./internal/auth` covers forged tokens, key rotation, provisioning, group sync, revalidation and logout
with a stand-in provider, and needs only PostgreSQL.
