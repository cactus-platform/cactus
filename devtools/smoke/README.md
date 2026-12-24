# Smoke test

`./smoke.sh` runs the whole slice against real services: it starts throwaway
Postgres, Redis, SeaweedFS and registry containers (compose project `cactus-smoke`, own
ports, nothing shared with a dev cluster), builds and starts the API, uploads
`app/` as a ZIP, waits for the images to be built and pushed, then calls the
functions through `/run/{project}/{alias}/...`. It also checks who may call
functions, users, groups, roles and limits, and caching, event streams, WebSockets and
settings. Everything is removed on exit
(`--keep` leaves it up).

Needs docker with compose, go, curl, zip, python3 and
[portless](https://portless.sh) with its proxy running (`portless proxy start`),
plus network access for `pip install cactuskit` during the image build.

## Local development with portless

Local services are reached by name, not by port:

| Service | URL |
|---|---|
| API | `https://api.cactus.localhost` |
| SeaweedFS (S3) | `https://seaweedfs.cactus.localhost` |
| OpenBao | `https://openbao.cactus.localhost` |
| Fake GitHub | `https://github.cactus.localhost` |

The smoke test uses `cactus-smoke` instead of `cactus` in these names.

Postgres (15432) and Redis (16379) are not HTTP. The registry stays on
`localhost:15000` because the docker daemon only allows plain HTTP on localhost.

To run the API by itself during development (it listens on `$PORT`):

```sh
cd cmaestro-api
portless api.cactus go run ./cmd/api   # https://api.cactus.localhost
```

The smoke test has names, ports and volumes of its own (`cactus-smoke`), so it can run
next to a development server. It removes them on exit.

The registry it uses (`CMAESTRO_REGISTRY_ENDPOINT`, `localhost:5001` by default)
must hold the runtime base image `cmaestro-python:3.12`, which function images are
built from.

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
