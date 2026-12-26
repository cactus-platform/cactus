# Watching calls

Cactus can tell what happened to a call: where its time went, why it started cold, what it printed,
which calls it made. **Everything here is off by default**, and a function needs no change for it.

| To know | Use | Kept in |
| --- | --- | --- |
| what happens now | `cactus logs -f` | memory of the API, always on: the last 1000 lines per project |
| everything about one call | `cactus invoke --debug` | the store, for `telemetry.debug_keep` |
| past calls, traces and logs | `GET /api/v1/telemetry/...`, `cactus logs --since 2h` | ClickHouse |
| totals, for alerts | Prometheus | Prometheus |

## Turning it on

An admin allows each kind of data by giving it a time to live. A project cannot do it alone: in
`cactus.yaml` these settings are refused until an admin sets a maximum.

```sh
cactus settings set telemetry.calls_keep 168h --max         # projects may ask for up to 7 days
cactus settings set telemetry.calls_keep 24h --project shop # or turn it on for one
cactus settings set telemetry.logs_keep 24h --project shop
cactus settings set telemetry.traces_sample 10% --project shop
cactus settings set telemetry.debug_keep 15m --project shop
```

Setting a value without `--project` or `--max` turns it on for every project.

`telemetry.traces_sample` keeps that part of the traces, chosen by trace so that none has holes, and
besides them those of calls that failed or were slower than `telemetry.slow`.

The API needs to know where data goes. Without these, calls are not kept and only debug calls work:

| Variable | About |
| --- | --- |
| `CMAESTRO_CLICKHOUSE_URL` | `http://host:8123`; Cactus creates its tables |
| `CMAESTRO_CLICKHOUSE_USER`, `_PASSWORD`, `_DATABASE` | the account that writes; the database is `cactus` by default |
| `CMAESTRO_CLICKHOUSE_READER`, `_READER_PASSWORD` | optional: another account for reading, which may only read |
| `CMAESTRO_OTLP_ENDPOINT`, `CMAESTRO_OTLP_HEADERS` | also sends traces to an OpenTelemetry collector (OTLP over HTTP, JSON); headers are `name=value,name=value` |
| `CMAESTRO_METRICS_ADDR` | such as `:9090`: serves `/metrics` there. It has no authentication: keep it private |

`./run.sh --history` starts ClickHouse in the local stack. For Kubernetes see the
[chart](https://github.com/cactus-platform/cactus/blob/main/deploy/helm/cactus/README.md#watching-calls).

## Debug calls and X-rays

```sh
cactus invoke --debug dev hello
curl -H "Authorization: Bearer $CACTUS_TOKEN" -H "X-Cactus-Debug: 1" -i "$CACTUS_API/run/shop/dev/hello"
```

A debug call answers with more headers, and its errors have their message and stack. Its X-ray has
every step, the reason for a cold start, the access decision, the output, the code that ran, and the
X-rays of the calls it made.

| Header | About |
| --- | --- |
| `X-Cactus-Xray` | where the X-ray is |
| `X-Cactus-Trace-Id` | the trace, the same for all calls that this one leads to |
| `X-Cactus-Function`, `-Environment`, `-Version`, `-Release` | what ran |
| `X-Cactus-Start` | `cold`, `warm` or `cache` |
| `X-Cactus-Failed-Stage`, `X-Cactus-Error-Code` | what went wrong |
| `Server-Timing` | the steps, which the developer tools of browsers show |

A call is a debug call only when all of this is true; otherwise the header has no effect:

- `telemetry.debug_keep` is not 0s for the project
- the caller has `log.read` on the function
- the environment is not **restricted**. `prod` and `production` always are, so are tags, and previews
  that use the variables of a restricted environment. Others can be:

```yaml
environments:
  staging: { branch: staging, restricted: true }
```

A call with the header `X-Cactus-Debug` never uses the cache.

## Reading the history

All need `telemetry.read`, which the roles `logReader`, `deployer` and `owner` have. X-rays need `log.read`.

| Request | Answer |
| --- | --- |
| `GET /api/v1/telemetry/calls?project=` | calls, newest first; `environment`, `function`, `outcome` (`error`, `refused`, `slow`, `cold`), `since`, `until`, `limit` |
| `GET /api/v1/telemetry/traces/{id}` | the steps of a trace, without those of projects you may not see |
| `GET /api/v1/telemetry/stats?project=` | calls, errors, cold starts, p50, p95 and p99 per function; `step=5m` for a series |
| `GET /api/v1/telemetry/map?project=` | which functions call each other, with calls, errors and p95; the last 15 minutes by default, 24 hours at most. Functions that you may not see have no name |
| `GET /api/v1/telemetry/usage?project=` | CPU and memory of the instances, measured every `telemetry.usage_every` |
| `GET /api/v1/telemetry/xray/{invocation}` | an X-ray; 202 while it may still be being written |
| `GET /api/v1/logs/lines?project=&since=2h` | past output; also `level=error`, for lines that are JSON with a `level` |

The sums are kept for 90 days, whatever `telemetry.calls_keep` says: they hold no single call.

## What is stored, and what is not

A call is stored as names, ids, times, sizes and codes. Its payload, headers, query string, path
parameters and caller are not. The text of errors is only in X-rays and logs. Secrets are removed
from logs before anything reads them. Deleting a project deletes its history.

## What it costs

A call is measured with a few readings of the clock, into memory that is used again, and handed to a
queue. It never waits for ClickHouse, Prometheus or a collector. When a queue is full, or a database
is down, data is dropped and counted in `cactus_telemetry_dropped_*`: calls go on. A crash of the API
loses about the last second.

`cd serve && go test -bench Invoke -benchmem ./invoke` measures what is added; a test fails when
observing allocates.
