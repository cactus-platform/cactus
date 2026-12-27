---
description: Every route of the API, how to authenticate, and the OpenAPI document.
---

# HTTP API

Every installation describes itself: `/docs` is a page to try calls on, and `/openapi.json` is the OpenAPI document. The document of the current version is also
[in the repository](https://github.com/cactus-platform/cactus/blob/main/docs/reference/openapi.json).

For Go, use the [SDK](https://docs.cactus.bluepelicansoft.com/saguaro/go-sdk/get-started).

## Authenticate

```sh
curl -H "Authorization: Bearer $CACTUS_TOKEN" "$CACTUS_API/api/v1/me"
```

| Token | For | Made with |
|---|---|---|
| personal | a person, with the rights of their roles | `cactus me token`, or `cactus user token` by an admin |
| API token | a program, with the scopes `admin`, `deploy`, `logs` or `invoke` | `cactus token create` |
| admin token | the first setup | the installation |

The right that each route needs is in [Access control](../access.md#actions-and-roles).

## Answers

Success has `data`, and failure has `error`:

```json
{ "data": { "status": "ready" } }
```

```json
{ "error": { "code": "repository_not_found", "message": "Repository not found" } }
```

Calls of functions are different: they answer what the function returned. See [errors](errors.md).

## Deploy with curl

An upload is a ZIP of the project, 10 MiB at most:

```sh
curl -H "Authorization: Bearer $CACTUS_TOKEN" \
  -F "platform.cactus.repository.name=shop" \
  -F "platform.cactus.repository.source=@shop.zip" \
  "$CACTUS_API/api/v1/repositories/"
```

To deploy to a project that exists, give `platform.cactus.repository.id` as well. The build goes on after the answer, which has the id of the
`deployment`: read `GET /api/v1/repositories/{id}/deployments/{deployment}` until its status is no longer `building`. It then has the reason of a failure.

More fields are optional:

| Field | About |
|---|---|
| `platform.cactus.deployment.environment` | an environment that `cactus.yaml` declares, instead of the main one |
| `platform.cactus.deployment.commit`, `.ref` | the full id of the commit, and its branch, to show in the history |
| `platform.cactus.deployment.dirty` | `true` when there were changes that are not in the commit |
| `platform.cactus.deployment.rebuild` | `true` to build every function again, also those that did not change |
| `platform.cactus.repository.manifest` | `{"app.py": "<sha256>", ...}` with every file of the project. The ZIP then only needs the files that `missing-files` names. The answer 409 `files_missing` means to send all of them |

## Routes

### Projects

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/repositories` | List the projects that you may see |  |  |
| `POST /api/v1/repositories` | Create a project: upload code (multipart), or create it empty (JSON) |  | `name` |
| `GET /api/v1/repositories/{id}` | Get a project and its build status |  |  |
| `PATCH /api/v1/repositories/{id}` | Rename a project |  | `name` |
| `DELETE /api/v1/repositories/{id}` | Delete a project and everything it owns | `force` |  |
| `POST /api/v1/repositories/{id}/missing-files` | Ask which files an upload has to contain, because the project never had them |  | `environment`, `files` |
| `GET /api/v1/repositories/{id}/environments` | List the environments of a project and their functions |  |  |
| `GET /api/v1/repositories/{id}/environments/{environment}` | Get one environment, tag or preview and its functions |  |  |
| `POST /api/v1/repositories/{id}/environments/{environment}/rollback` | Serve an earlier deployment of an environment again, without building |  | `deployment` |
| `POST /api/v1/repositories/{id}/environments/{environment}/promote` | Serve in an environment what the stage before it serves, without building |  | `from`, `deployment` |
| `GET /api/v1/repositories/{id}/domains` | List the domains of a project |  |  |
| `POST /api/v1/repositories/{id}/domains` | Let a domain lead to an environment, once its DNS shows whose it is; only an administrator may trust it without |  | `host`, `environment`, `trust` |
| `POST /api/v1/repositories/{id}/domains/{host}/verify` | Read the DNS record of a domain, and open the domain |  |  |
| `DELETE /api/v1/repositories/{id}/domains/{host}` | Take a domain from a project |  |  |
| `GET /api/v1/repositories/{id}/deployments` | List the deployments of a project, newest first | `environment`, `limit`, `before` |  |
| `GET /api/v1/repositories/{id}/deployments/{deployment}` | Get a deployment, with its diagnostics and the end of the output of a failed build |  |  |

### Functions

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/functions` | List the functions that you may see or call | `project`, `environment`, `attribute`, `details` |  |
| `GET /api/v1/functions/{project}/{environment}/{function}` | Get a function with its settings |  |  |

### Runs

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/runs/{project}` | List the runs of a project, the newest first, without their data | `environment`, `function`, `state`, `before`, `limit` |  |
| `POST /api/v1/runs/{project}` | Run a function now or later, without waiting for it |  | `delay`, `environment`, `function`, `input` |
| `GET /api/v1/runs/{project}/{id}` | Get a run with its input, result and attempts |  |  |
| `POST /api/v1/runs/{project}/{id}/cancel` | Cancel a run; one that is running is stopped |  |  |
| `POST /api/v1/runs/{project}/{id}/restart` | Begin a run that is over again, with the same input |  |  |
| `POST /api/v1/runs/{project}/{id}/events/{event}` | Send an event to a workflow, which waits for it or will |  |  |

Functions put work in a queue with `POST /runs`: see [schedules and queues](../runs.md#queues). They send events to a workflow with
`POST /runs/{id}/events/{event}`.

### Variables and environments

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/env/{project}/{environment}` | List the names of the variables of an environment |  |  |
| `DELETE /api/v1/env/{project}/{environment}` | Stop serving an environment | `secrets` |  |
| `GET /api/v1/env/{project}/{environment}/{name}` | Get the version of a variable, never its value |  |  |
| `PUT /api/v1/env/{project}/{environment}/{name}` | Set a variable |  | `value` |
| `DELETE /api/v1/env/{project}/{environment}/{name}` | Delete a variable |  |  |

### Git

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/bindings/{id}` | Get the git repository that deploys a project |  |  |
| `PUT /api/v1/bindings/{id}` | Bind a project to a git repository, so that pushes deploy it |  | `name`, `owner`, `provider` |
| `DELETE /api/v1/bindings/{id}` | Unbind a project, so that pushes no longer deploy it |  |  |
| `POST /api/v1/hooks/{provider}` | Receive a signed webhook of a git provider |  |  |

### Logs

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/logs` | Follow the output of functions, as server-sent events | `project`, `environment`, `function`, `invocation`, `contains`, `level`, `backlog` |  |
| `GET /api/v1/logs/lines` | Read the last lines that functions wrote | `project`, `environment`, `function`, `invocation`, `contains`, `level`, `since`, `until`, `limit` |  |

### Telemetry

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/telemetry/calls` | List past calls, refused ones included | `project`, `environment`, `function`, `since`, `until`, `outcome`, `invocation`, `trace`, `limit` |  |
| `GET /api/v1/telemetry/map` | Read which functions call each other | `project`, `environment`, `since` |  |
| `GET /api/v1/telemetry/stats` | Sum up calls per function: errors, cold starts, p50, p95 and p99 | `project`, `environment`, `function`, `since`, `until`, `step` |  |
| `GET /api/v1/telemetry/traces/{trace}` | Read a trace, as far as you may see it |  |  |
| `GET /api/v1/telemetry/usage` | Read the CPU and memory of instances | `project`, `environment`, `function`, `since`, `until`, `limit` |  |
| `GET /api/v1/telemetry/xray/{invocation}` | Read everything about a debug call |  |  |

### Settings

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/settings` | List the settings of the platform or of a project | `project` |  |
| `PUT /api/v1/settings/{key}` | Change a setting; the next call has it | `project`, `max` | `value` |
| `DELETE /api/v1/settings/{key}` | Go back to the value a setting has without this one | `project`, `max` |  |

### Platform

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/stack` | Read the state of the services that Cactus runs on |  |  |

### You

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/me` | Tell who is calling, and their rights |  |  |
| `GET /api/v1/me/tokens` | List your personal tokens |  |  |
| `POST /api/v1/me/tokens` | Create a personal token for yourself; its secret is shown once |  | `expires_in`, `name` |
| `DELETE /api/v1/me/tokens/{token}` | Revoke one of your personal tokens |  |  |

### Users and groups

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/groups` | List the groups and their members |  |  |
| `POST /api/v1/groups` | Create a group |  | `name` |
| `DELETE /api/v1/groups/{group}` | Delete a group and the roles it gives |  |  |
| `PUT /api/v1/groups/{group}/members/{user}` | Add a user to a group |  |  |
| `DELETE /api/v1/groups/{group}/members/{user}` | Remove a user from a group |  |  |
| `GET /api/v1/users` | List the users |  |  |
| `POST /api/v1/users` | Create a user |  | `email`, `name` |
| `PATCH /api/v1/users/{user}` | Change the email of a user, or disable them |  | `disabled`, `email` |
| `GET /api/v1/users/{user}/tokens` | List the personal tokens of a user |  |  |
| `POST /api/v1/users/{user}/tokens` | Create a personal token for a user; its secret is shown once |  | `expires_in`, `name` |
| `DELETE /api/v1/users/{user}/tokens/{token}` | Revoke a personal token of a user |  |  |

### Rights

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/access` | Tell whether a user or a function could do something, and why | `action`, `on`, `user`, `as` |  |
| `GET /api/v1/limits/{project}` | Get what the functions of a project may do at most |  |  |
| `PUT /api/v1/limits/{project}` | Set what the functions of a project may do at most |  | `allow` |
| `DELETE /api/v1/limits/{project}` | Go back to the default limit |  |  |
| `GET /api/v1/roles` | List the roles that users and groups have |  |  |
| `POST /api/v1/roles` | Give a role to a user or a group, on a project or a pattern such as shop/prod |  | `group`, `on`, `role`, `user` |
| `DELETE /api/v1/roles/{id}` | Take a role back |  |  |

### Tokens for programs

| Route | About | Query | JSON body |
|---|---|---|---|
| `GET /api/v1/tokens` | List the API tokens, without their secrets |  |  |
| `POST /api/v1/tokens` | Create an API token for a program; its secret is shown once |  | `expires_in`, `name`, `project`, `scopes` |
| `DELETE /api/v1/tokens/{id}` | Revoke an API token |  |  |

### Call functions

| Route | About | Query | JSON body |
|---|---|---|---|
| `POST /call/{project}/preview/{owner}/{name}/{pr}/{function}` | Call a function of a pull request preview |  |  |
| `POST /call/{project}/{alias}/{function}` | Call a function by its name; the project is a name or an id |  |  |

### WebSockets, from functions

| Route | About | Query | JSON body |
|---|---|---|---|

## Not in the document

| Route | About |
|---|---|
| `ANY /run/{project id}/{alias}/...` | call a function by its route. See [Call functions](../build/calling-functions.md) |
| `ANY /run/{project id}/preview/{owner}/{project name}/{number}/...` | the same, for a preview |
| `ANY /a/{project}/{alias}/...`, `ANY /a/{project}/preview/{owner}/{project name}/{number}/...` | the same, with the name or the id of the project. See [Addresses](../build/addresses.md) |
| `GET /healthz` | whether the API answers |
