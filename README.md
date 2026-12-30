# Idaten

Idaten (ee-dah-ten) is team messaging for people who run platforms: channels, threads, calls, live pages, playbooks and Jira, in one self-hosted application.

One 21 MB binary holds the server and the interface. It needs PostgreSQL and a place for files. It runs as identical pods on Kubernetes, signs people in through Keycloak, uses the validated Go FIPS 140-3 module, and never calls out unless you configure it to.

![Catch up: everything waiting for you in one list](docs/images/catch-up.png)

To learn your way around, press the question mark at the bottom left of the app, or F1. It outlines everything the screen in front of you can do, says what each thing is for, and takes you through the other screens. A screen with nothing on it yet is filled with examples while it is explained.

![Show me around: each control outlined and numbered, with a list that explains them](docs/images/show-me-around.png)

The same button has eleven walkthroughs, such as settling a question, taking an alert or following an upgrade. They run in a practice space with a made-up team that exists only in the browser tab, so nothing pressed there reaches the server or anybody else.

![A walkthrough: the next control is outlined and the list beside it says what to do](docs/images/walkthrough.png)

| Read | For |
|---|---|
| [Ultra and everyday shortcuts](docs/ULTRA.md) | Optional motion, follow-ups, Undo send, focus profiles, incident replay and shift handover |
| [docs/PARITY.md](docs/PARITY.md) | What it replaces in Mattermost Enterprise, and what it does not |
| [docs/OPERATIONS.md](docs/OPERATIONS.md) | Installing and running it |
| [deploy/keycloak](deploy/keycloak/README.md) | The Keycloak client |
| [docs/MIGRATING.md](docs/MIGRATING.md) | Moving from Mattermost |
| [docs/SECURITY.md](docs/SECURITY.md) | Trust boundaries, access rules, known limits |
| [docs/INTEGRATIONS.md](docs/INTEGRATIONS.md) | Webhooks, commands, bots, notifications, AI |
| [docs/API.md](docs/API.md) | REST and socket reference |
| [docs/PROVENANCE.md](docs/PROVENANCE.md) | Where the code, formats and dependencies come from, and how to keep that clean |

## Try it on a laptop

Needs Go 1.27, Node 22 and PostgreSQL 16.

```bash
createdb idaten_dev
(cd web && npm ci && npm run build)
go build -mod=vendor -o bin/idaten ./cmd/idaten
source test/dev.env.example && export IDATEN_PUBLIC_URL=http://127.0.0.1:8080
bin/idaten migrate
echo 'a long enough password' | bin/idaten admin you you@example.test
bin/idaten serve
```

For a Jira to play with: `go run ./test/fakejira -listen :8190 -webhook 'http://127.0.0.1:8080/hooks/jira?secret=dev'`, then link your account with the token `alice-pat`. For a real Keycloak: `test/keycloak/README.md`.

## Try it on Kubernetes

Build and push the image as below, then:

```bash
helm install idaten deploy/helm/idaten -n idaten --create-namespace \
  --set trial.enabled=true,image.repository=registry.example.mil/platform/idaten
```

That brings its own database and an admin account, and prints how to sign in. [docs/OPERATIONS.md](docs/OPERATIONS.md) has the values for a real installation.

## Build the image

```bash
docker build --build-arg VERSION=0.1.0 -t registry.example.mil/platform/idaten:0.1.0 .
```

Every base image is a build argument, and Go dependencies are vendored, so it builds inside an air gap with an npm mirror.

## Layout

`cmd/idaten` entry point · `internal/core` access rules, events, jobs · `internal/ws` delivery · `internal/{auth,chat,files,work,collab,integrations,notify,admin}` one package per area · `web` interface · `deploy` Helm, Flux, Keycloak · `test` fake Jira, load generator, Keycloak tests

## Test

```bash
IDATEN_TEST_DATABASE_URL=postgres://… go test ./...
(cd web && npm run check && npm test)
```

## Names

Mattermost, Slack, Jira, Atlassian, Keycloak, GitLab and other product names are trademarks of their owners. They appear here to say what Idaten works with or imports from. Idaten is not affiliated with, endorsed by or sponsored by any of them.

The running server lists the third-party software it contains, with license texts, at `/third-party-notices.txt`.
