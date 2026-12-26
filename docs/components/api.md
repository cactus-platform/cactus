---
description: cmaestro-api, the one process that runs Cactus.
---

# API

`cmaestro-api` is the only long-running program of Cactus itself. It listens on `$PORT`, 8080 by default.

| Path | Serves | Who |
|---|---|---|
| `/run/...`, `/call/...` | functions | whoever the function's `visibility` allows |
| `/connections` | open WebSockets | functions, for their own environment |
| `/api/v1/...` | administration | users, API tokens and functions with a right |
| `/api/v1/hooks/{provider}` | Git webhooks | signed deliveries |
| `/openapi.json`, `/docs` | its own description | anyone |
| `/healthz` | whether the process answers. It does not test the services behind it | anyone |

## Inside

| Package, below `internal/` | Role |
|---|---|
| `bootstrap` | reads the configuration, connects, builds the services |
| `api/gateway` | `/run`, `/call` and `/connections` |
| `api/v1/handlers` | one package per group of admin routes |
| `api/transport/http` | router, answers, OpenAPI document |
| `auth` | turns a token or a pass into a caller |
| `people` | users, groups, roles, personal tokens, limits |
| `ingest` | runs the pipeline in the background and publishes |
| `hooks` | checks webhooks and turns them into builds |
| `settings`, `store`, `replies`, `sessions` | settings, and what is kept in the store |
| `history`, `metrics`, `otlp`, `usage`, `xray` | where measurements go |

## Start and stop

At start it creates or completes its Postgres tables, and starts the `warm` instances. It refuses to start without `CMAESTRO_ADMIN_TOKEN`,
`CMAESTRO_PASS_KEY` or a required service.

On `SIGTERM` it takes no new calls, lets those in progress finish for 15 seconds, closes the WebSockets with code 1001, then stops every instance.

## What it runs

The image has `docker`, `kubectl`, `python3` and `node`, which the API calls to build images, start instances and read source code.

All its variables: [environment variables](../reference/environment-variables.md).
