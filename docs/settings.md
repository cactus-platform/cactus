# Settings

Every timeout, size and limit of Cactus is a setting. Changing one needs no restart: the next call
has the new value.

```sh
cactus settings list                               # the platform
cactus settings list --project shop                # what applies to one project
cactus settings set call.timeout 1m                # for every project
cactus settings set stream.max_open 50 --project shop
cactus settings set call.timeout 10m --max         # the most that cactus.yaml may ask for
cactus settings reset stream.max_open --project shop
```

Changing a setting takes the platform administrator role. Whoever may see a project can list its
settings.

A project can choose its own values in `cactus.yaml`. They apply once its main environment serves
the deploy, to all its environments; a preview does not change them.

```yaml
settings:
  call.timeout: 2m
  session.max_size: 128KiB
```

The first of these that exists applies:

1. the value an admin set for the project
2. the value in the project's `cactus.yaml`, at most the maximum an admin set
3. the value an admin set for the platform
4. the default below

A deploy fails when `cactus.yaml` has an unknown setting, a value out of range, or one above the
maximum. It warns when an admin's value replaces one of the file.

| Setting | Default | About |
| --- | --- | --- |
| `call.timeout` | 30s | how long a call may take when the function does not say |
| `call.max_body` | 1MiB | largest request body |
| `call.max_response` | 6MiB | largest response that is not streamed; for Python, only when set |
| `pool.max_idle` | 4 | idle instances kept per function and environment |
| `pool.idle_ttl` | 5m | how long an instance may stay idle |
| `pool.max_warm` | 16 | most instances that 'warm' can keep alive per function and environment |
| `cache.max_ttl` | 24h | longest time a reply may stay cached; 0s turns the cache off |
| `cache.max_reply` | 1MiB | largest reply that is cached |
| `cache.compress_above` | 1KiB | cached text above this size is stored compressed |
| `stream.max_open` | 20 | open streams per function and environment; each holds an instance |
| `stream.heartbeat` | 15s | how often an idle event stream or WebSocket shows that it is alive |
| `websocket.max_stateful` | 20 | open connections per stateful function and environment; each holds an instance |
| `websocket.max_message` | 1MiB | largest message in either direction |
| `session.max_size` | 64KiB | largest session of one connection, as JSON |
| `session.project_share` | 50% | how much of the store the sessions of a project may fill before its new connections are refused |
| `session.refuse_above` | 80% | how full of sessions the store may be before every new connection is refused |
| `runs.max_depth` | 10 | Runs that may lead to one another, one after the other |
| `runs.timeout` | 1h | how long Runs may go on leading to others; requested delays do not count |
| `runs.max_total` | 1000 | Runs that one may lead to, counting every branch |
| `workflow.timeout` | 720h | how long a workflow may take, its waits included |
| `workflow.max_steps` | 1000 | steps that one workflow may begin |
| `telemetry.calls_keep` | 0s | how long the history of calls and their traces is kept; 0s keeps none |
| `telemetry.logs_keep` | 0s | how long the output of functions is kept; 0s keeps only the last lines, in memory |
| `telemetry.traces_sample` | 0% | how many traces are kept, besides failed and slow calls; 0% keeps none at all |
| `telemetry.debug_keep` | 0s | how long the X-ray of a debug call is kept; 0s refuses debug calls |
| `telemetry.slow` | 1s | calls that take longer count as slow, and keep their trace |
| `telemetry.usage_every` | 0s | how often the CPU and memory of instances are measured; 0s never does |
| `env.refresh` | 30s | how soon a rotated secret reaches new instances |

`telemetry.calls_keep`, `logs_keep`, `traces_sample` and `debug_keep` are locked: `cactus.yaml` cannot
turn them on until an admin allows it with `--max`.

`session.refuse_above`, `telemetry.usage_every` and `env.refresh` are about the whole platform, so a project cannot have its
own. The variable `CMAESTRO_ENV_REFRESH` of the API, when set, wins over `env.refresh`.

A function's own `timeout` wins over `call.timeout`. The resources of a function are not settings:
they are part of its declaration.

Values are kept in the Postgres table `settings`. The API copies them to the store, where calls read
them, on every change and every 10 seconds. That is also how soon a row edited by hand is used.
