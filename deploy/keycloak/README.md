# Keycloak setup

`realm-idaten.json` holds the realm `idaten`: a confidential client `idaten` with PKCE (S256) required and
back-channel logout; client roles `admin`, `guest` and `compliance_officer`; and mappers for full group paths,
client roles and the `clearance` user attribute. It holds no users and no secrets; Keycloak generates the client
secret on import.

## Import

The file takes two values from Keycloak's environment at startup import (`kc.sh start --import-realm`, file in
`data/import/`):

| Variable | Example |
|---|---|
| `IDATEN_PUBLIC_URL` | `https://chat.example.mil` (no trailing slash) |
| `IDATEN_BACKCHANNEL_URL` | `http://idaten.idaten.svc:8080/api/v1/auth/oidc/backchannel-logout` |

Importing through the admin console does not substitute them; edit the file first. To add only the client to an
existing realm, copy the client, its roles and the `clearance` user-profile attribute. Then copy the client secret
from the Credentials tab into a Kubernetes secret.

Keep `clearance` editable by admins only, as shipped: channel access rules trust it.

## Idaten settings

| Variable | Value |
|---|---|
| `IDATEN_OIDC_ISSUER` | `https://keycloak.example.mil/realms/idaten`, exactly as Keycloak states it |
| `IDATEN_OIDC_CLIENT_SECRET_FILE` | mounted client secret |
| `IDATEN_OIDC_INTERNAL_URL` | optional, such as `http://keycloak.keycloak.svc:8080/realms/idaten` |
| `IDATEN_OIDC_CA_FILE` | private CA bundle, if any |
| `IDATEN_OIDC_ATTRIBUTE_CLAIMS` | `clearance` |
| `IDATEN_OIDC_REQUIRED_GROUPS` | optional, such as `/platform,/cyber` (at least one) |
| `IDATEN_OIDC_REVALIDATE_EVERY` | default `5m`; `0` turns revalidation off |
| `IDATEN_SESSION_TTL`, `IDATEN_SESSION_IDLE` | default `12h`, off |

With `IDATEN_OIDC_INTERNAL_URL`, start Keycloak with `--hostname=https://keycloak.example.mil` and
`--hostname-backchannel-dynamic=true`, so that the issuer stays the public one on in-cluster calls.

Network: Idaten must reach Keycloak, and Keycloak must reach Idaten on port 8080 for back-channel logout.

## Behaviour to know

- Accounts are keyed on issuer and subject. Changing the issuer URL creates new accounts.
- An imported (Mattermost) account is linked on first sign-in only when Keycloak marks the email verified, matching
  by email, then by username. Keep self-registration and username changes off.
- A removed role or group takes effect at the next revalidation. A sign-out from the Keycloak admin console takes
  effect within seconds (Keycloak sends one logout token for "sign out all sessions", so Idaten then refreshes the
  person's other sessions to find the ones that ended). Disabling a user in Keycloak takes effect at the next revalidation.
- Revalidation refreshes the Keycloak session, including for people who only have the app open. Use
  `IDATEN_SESSION_IDLE` or Keycloak's maximum session lifespan to limit it.
- **Personal access tokens are not revalidated with Keycloak.** When someone leaves, deactivate the account in
  Idaten as well.
- Terms of service are enforced by the interface, not by the server.

## Break-glass account

With `IDATEN_LOCAL_LOGIN=true`:

```sh
kubectl exec -i deploy/idaten -- idaten admin <username> <email> < password-file
```

The password needs 15 characters or more. Running the command again resets it and reactivates the account.
