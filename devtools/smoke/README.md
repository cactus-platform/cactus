# Smoke test

`./smoke.sh` runs the whole slice against real services: it starts throwaway
Postgres, Redis, SeaweedFS and registry containers (own compose project, own
ports, nothing shared with a dev cluster), builds and starts the API, uploads
`app/` as a ZIP, waits for the images to be built and pushed, then calls the
functions through `/run/{project}/{alias}/...`. Everything is removed on exit
(`--keep` leaves it up).

Needs docker with compose, go, curl, zip and python3, plus network access for
`pip install cactuskit` during the image build.

## Local development with portless

The API listens on `$PORT` (8080 when unset), so it runs behind
[portless](https://portless.sh) with a stable named URL instead of a port:

```sh
cd cmaestro-api
portless cactus-api go run ./cmd/api
# then e.g. http://cactus-api.localhost/healthz, see `portless list` for the exact URL
```

The smoke script picks a free `PORT` itself so it never collides with that.

## Authentication

The API requires a bearer token. The smoke script starts it with
`CMAESTRO_ADMIN_TOKEN` (the bootstrap admin token), creates a project-scoped
token with `cactus token create`, and checks that it is confined to its project
and stops working once revoked. For local development without tokens, start the
API with `CMAESTRO_AUTH=disabled`.

## Secrets

Secrets are stored at `<project id>/<environment>/<NAME>` in the default secret
store. The smoke script deploys a project that needs `API_KEY`, checks that the
alias does not move while it is missing, sets it with `cactus env set`, redeploys,
and rotates it the same way.
