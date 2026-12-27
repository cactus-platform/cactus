---
description: Every variable that the API reads.
---

# Environment variables

These configure the **API**. The Helm chart and `run.sh` set them for you. What can change while Cactus runs is a
[setting](../settings.md) instead.

## Required

| Variable | About |
|---|---|
| `CMAESTRO_ADMIN_TOKEN` | the first token, 24 characters or more |
| `CMAESTRO_PASS_KEY` | signs the identity of functions, 32 or more |
| `CMAESTRO_SQL_ENDPOINT`, `_PORT`, `_USER`, `_PASSWD` | Postgres |
| `CMAESTRO_KEYVAL_ENDPOINT`, `_USERNAME`, `_PASSWORD` | Redis. Without authentication, give any value |
| `CMAESTRO_ARTIFACT_ENDPOINT`, `_ACCESS_KEY`, `_SECRET_KEY` | S3 |

## Optional services

| Variable | Without it |
|---|---|
| `CMAESTRO_OPENBAO_ADDR`, `_TOKEN`, `_MOUNT` | no secrets and no Git deploys. The mount is `secret` by default |
| `CMAESTRO_STORE_ENDPOINT`, `_PASSWORD`, `_TIMEOUT` | no cache, and only `stateful` WebSockets |
| `CMAESTRO_CLICKHOUSE_URL`, `_USER`, `_PASSWORD`, `_DATABASE`, `_READER`, `_READER_PASSWORD` | no history |
| `CMAESTRO_SCHEDULER_URL`, `CMAESTRO_SCHEDULER_TOKEN` | no `cron`, `queue` and `webhook` triggers, and no workflows. The token has 24 characters or more, and the scheduler has the same |
| `CMAESTRO_OTLP_ENDPOINT`, `CMAESTRO_OTLP_HEADERS` | traces are not sent elsewhere |
| `CMAESTRO_METRICS_ADDR` | no `/metrics` |

## Behaviour

| Variable | Default | About |
|---|---|---|
| `PORT` | `8080` | where it listens |
| `CMAESTRO_PUBLIC_URL` | | its address, linked from commit statuses and shown with every environment |
| `CMAESTRO_FUNCTIONS_DOMAIN` | | a [wildcard domain](../build/addresses.md#a-wildcard-domain) for functions, with a port if it is not the usual one |
| `CMAESTRO_SQL_DATABASE` | `platform.cmaestro` | |
| `CMAESTRO_REGISTRY_ENDPOINT` | `localhost:5001` | where images are pushed |
| `CMAESTRO_SANDBOX` | `docker` | `docker` or `pod` |
| `CMAESTRO_FUNCTIONS_API` | | the API's address as functions see it. Without it they cannot reach Cactus |
| `CMAESTRO_FUNCTIONS_NETWORK` | | a Docker network that leads only to the API |
| `CMAESTRO_FUNCTIONS_NAMESPACE` | `cactus-functions` | for pods |
| `CMAESTRO_KUBE_CONTEXT` | the current one | for pods |
| `CMAESTRO_KUBECTL_BIN`, `CMAESTRO_DOCKER_BIN` | `kubectl`, `docker` | |
| `CMAESTRO_GITHUB_API` | GitHub's | for GitHub Enterprise, or tests |
| `CMAESTRO_PASS_KEY_PREVIOUS` | | the old key, while it is being replaced |
| `CMAESTRO_ENV_REFRESH` | | wins over the setting `env.refresh` |
| `CMAESTRO_AUTH` | | `disabled` makes everyone an administrator. **Local development only** |

## In a function

| Variable | About |
|---|---|
| `CACTUS_API` | the address of Cactus, with `network` `cactus` or `full` |
| yours | those of its environment in `cactus.yaml` |

## In the CLI

`CACTUS_API`, `CACTUS_TOKEN` and `CACTUS_PROFILE`. See [Install the CLI](../get-started/install-cli.md#connect).
