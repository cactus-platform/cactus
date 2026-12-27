---
description: Statuses and codes of calls, of the admin API, and of deploys.
---

# Errors

## Calls

An error of the platform looks like this. An answer that the function chose is sent as it is.

```json
{ "error": { "code": "route_not_found", "message": "no such route" } }
```

| Status | Code | Meaning |
|---|---|---|
| 400 | `invalid_json` | the body is not JSON |
| 400 | `missing_parameter` | a call by name lacks a path parameter |
| 404 | `project_not_found` | |
| 404 | `alias_not_found` | no such environment or tag, or the preview expired |
| 404 | `route_not_found` | no such function or path, **or the caller may not call it** |
| 405 | `method_not_allowed` | the header `Allow` lists the methods |
| 413 | `payload_too_large` | above `call.max_body` |
| 426 | `upgrade_required` | the function takes WebSockets |
| 429 | `too_many_requests` | `max_concurrency`, or too many streams or connections |
| 500 | `handler_error` | the function failed. The details are in its log |
| 502 | `unavailable` | the instance could not start, or stopped |
| 401 | `invalid_signature` | a [webhook](../runs.md#webhooks) that is not signed with the secret, or too old |
| 400 | `invalid_webhook` | a signed webhook that is not JSON, or has no id |
| 403 | `foreign_origin` | a page of another site wants a WebSocket, with cookies |
| 502 | `response_too_large` | above `call.max_response` |
| 502 | `bad_response` | the function chose an invalid status |
| 503 | `unavailable` | access, settings or the database could not be read |
| 503 | `no_room` | the store is full of sessions |
| 504 | `timeout` | the function took too long |

To see why, make a [debug call](../observability.md#debug-calls-and-x-rays).

## Runs

What `cactus.enqueue` can fail with, or a [Run](../runs.md) can end with.

| Code | Meaning |
|---|---|
| `queue_not_found`, `function_not_found` | nothing in the environment takes it |
| `input_too_large`, `result_too_large` | more than 1 MiB |
| `runs_max_depth`, `runs_timeout`, `runs_max_total` | a limit of Runs that lead to one another |
| `scheduler_unavailable` | there is no scheduler, or it does not answer. The Run was not created |
| `function_gone` | the environment does not serve the function, or its schedule, any more |
| `function_status` | the function answered with a status of 400 or more |
| `wait_timeout` | the event that a step of a [workflow](../workflows.md) waited for did not come |
| `expression_error` | an expression of a workflow failed, such as one that reads a field that is not there |
| `workflow_timeout`, `workflow_max_steps`, `workflow_too_large` | a limit of workflows |
| `replay_mismatch` | a [workflow in code](../workflows.md#a-function-with-steps) did not ask for the same steps as before |
| `workflow_as_step` | a workflow cannot be a step of another one |
| `run_not_found`, `run_finished`, `run_not_workflow`, `run_is_step`, `too_many_events` | an event, a cancel or a restart that does not fit the Run |
| `result_unknown` | the function was tried several times, and each time its result was lost |

## Admin API

```json
{ "error": { "code": "unauthorized", "message": "A valid API token is required" } }
```

401 means that the token is missing, wrong, expired or revoked. 403 means that the caller lacks the right; `cactus access check` says why.

`domain_not_verified` means that the TXT record of a [domain](../build/addresses.md#a-domain-of-your-own) is not there yet, and `domain_taken` that another project has the
domain.

## CLI

The exit code is 0, 1 when a command fails, and 2 when it is used wrongly.

## Deploy errors

They are in the API's log and, for Git, in the commit status.

| Code | About |
|---|---|
| `CFG100` | `cactus.yaml` is not valid YAML, or has an unknown field |
| `CFG101` to `CFG125` | a field has a wrong value; the message names it |
| `CFG114` | *warning:* `routing` and `domain` have no effect: see [Addresses](../build/addresses.md) |
| `CFG130` | `middlewares` in `cactus.yaml`: declare them in code |
| `CFG131` | *warning:* the file names a function that does not exist |
| `CFG132` | *warning:* the file overrides the code |
| `CFG133` | `attributes` contradict each other |
| `CFG134`, `CFG135` | `visibility` or `scopes` are invalid, or name an unknown project |
| `CFG136`, `CFG137` | *warnings:* open to every project; a scope beyond the limit |
| `CFG138` | *warning:* a method is more visible than its class |
| `CFG140`, `CFG141` | `settings`: a problem; a *warning* that an admin's value wins |
| `CFG142`, `CFG143` | `cache` does not fit the function; as a default, a *warning* |
| `CFG144` | a WebSocket is combined with something it does not support |
| `TRG101`, `TRG102` | a trigger that does not exist, or that Cactus does not support yet |
| `TRG103` | a trigger lacks a parameter, or has an unknown one |
| `TRG104` | *warning:* `retries`, `on_success` or `on_error` on a function that only requests start |
| `TRG105` | a schedule or its time zone cannot be read, or never comes |
| `TRG106` | `auth`, middlewares, a required argument or the raw request, on a function that starts without one |
| `TRG107` | `cron`, `queue`, `webhook` or a workflow on a Cactus without a scheduler |
| `TRG108` | two functions take the same queue |
| `TRG109` | a destination that does not exist, or needs a request |
| `TRG110` | a webhook names a variable that no environment of `cactus.yaml` has |
| `WFL101` | a file in `workflows/` cannot be read, has an unknown field, or the name of another function |
| `WFL102` | a step lacks something, or says too much |
| `WFL103` | steps that wait for each other, or for one that does not exist |
| `WFL104` | a step calls a function that does not exist, or that cannot be a step |
| `WFL105` | an expression cannot be read, or uses the result of a step that may not be there yet |
| `WFL106` | `auth`, middlewares, `cache` or a WebSocket on a workflow |
| `SRC101` | *warning:* the imports of a file cannot be followed, so its functions are rebuilt with every change |
| `SRC102`, `SRC103` | `source.include` has a path that is not in the project; a *warning* that nothing matches it |
| `PY004` | an option that does not exist, was removed, or belongs on a method and not on its class |
| `PY007` | both `triggers` and `entries`, its former name |
| `PY008` | something decorated that Cactus cannot deploy from where it is; a *warning* inside of a function, and for a method that a class inherits |
| `PY009` | *warning:* a decorated class without decorated methods |
| `PY...`, `JS...`, `GO...` | a declaration in code. See the guides of [Python](https://github.com/qerdinger/cactuskit/blob/main/docs/python.md), [Node.js](https://github.com/qerdinger/cactuskit/blob/main/docs/node.md) and [Go](https://github.com/qerdinger/cactuskit/blob/main/docs/go.md) |
