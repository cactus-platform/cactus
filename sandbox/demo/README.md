# Demo projects

Small projects to try the platform with. Start the local stack first (`./run.sh` at the
repository root), then in another terminal, from the repository root:

```sh
export CACTUS_API=https://api.cactus.localhost CACTUS_TOKEN=$(cat .cactus-dev/admin-token)
devtools/cli.sh   # downloads the command line to bin/cactus
export PATH="$PWD/bin:$PATH"
```

| Project | Shows |
|---|---|
| `hello-world` | one GET and one POST function, logs |
| `hello-go` | the same in Go, declared with `//cactus:function` (no SDK), plus a `net/http` app serving every method and path |
| `hello-node` | TypeScript: routes, statuses, `auth`, middlewares in order and in parallel, raw HTTP |
| `realtime` | a cached reply, an event stream, a chat over WebSockets with one call per message, and a game with one instance per connection |
| `text-tools` | several functions, input checks, error statuses |
| `greeter-with-secrets` | environment variables and a secret |
| `slugify` | a dependency from `requirements.txt` |
| `recursion` | CPU-heavy recursion: Fibonacci (naive and memoized), N-queens |
| `xray` | a function that calls two others: the X-ray of a call, traces, logs by level |
| `stress` | memory, CPU and the 30s timeout |
| `jobs` | a queue, a delay, a schedule, retries, `on_success` and `on_error` |
| `shop-workflows` | one order as a graph in a file, as a chain and as a function: approval, a parallel step, a refund |
| `webhooks` | a webhook of GitHub whose signature Cactus checks, with a script that sends one |
| `jobs-go` | the same ideas in Go without an SDK: a controller, a schedule, a queue and a workflow file |
| `workflow-node` | TypeScript: bookings at the same time that are canceled when one fails, a queue and a schedule |

## Deploy and call

Run these inside a project folder. The first deploy takes `--name`; the project id is then
remembered in `.cactus-project`.

```sh
cd sandbox/demo/hello-world
cactus deploy . --name hello-world
cactus invoke prod "hello?name=cactus"
cactus invoke prod echo --data '{"a": 1}'
cactus logs --function hello
```

```sh
cd sandbox/demo/text-tools
cactus deploy . --name text-tools
cactus invoke prod count --data '{"text": "to be or not to be"}'
cactus invoke prod reverse --data '{"text": "cactus"}'
cactus invoke prod "fizzbuzz?n=15"
```

```sh
cd sandbox/demo/slugify
cactus deploy . --name slugify
cactus invoke prod "slug?title=Hello%20Cactus%20World"
```

### greeter-with-secrets

A project cannot have a secret before it exists, so the **first deploy fails on purpose**:
the environment does not go live while `API_TOKEN` is missing. Set it, then deploy again.

```sh
cd sandbox/demo/greeter-with-secrets
cactus deploy . --name greeter-with-secrets   # fails: API_TOKEN is not set
cactus env set API_TOKEN=demo-token-123456
cactus deploy .
cactus invoke prod "greet?name=cactus"
cactus logs --function greet                  # the token shows as ***
```

The local secret store runs in dev mode: set the secret again after restarting the services.

### recursion

```sh
cd sandbox/demo/recursion
cactus deploy . --name recursion
cactus invoke prod "fib?n=30"          # naive: compare compute_ms with n=32
cactus invoke prod "fib_memo?n=900"    # memoized: much larger n, far less work
cactus invoke prod "nqueens?n=10"
```

### hello-node

```sh
cd sandbox/demo/hello-node
cactus deploy . --name hello-node
cactus invoke prod "hello?name=cactus"
cactus invoke prod order/0             # 404, chosen by the function
curl -H 'X-Api-Key: demo' -H 'X-User: ada' "$CACTUS_API/run/<project id>/prod/me"
```

### realtime

```sh
cd sandbox/demo/realtime
cactus deploy . --name realtime
cactus invoke prod countdown           # one event per second
curl -i "$CACTUS_API/run/<project id>/prod/now"   # twice: X-Cactus-Cache says hit
npx wscat -c "wss://api.cactus.localhost/run/<project id>/prod/chat?name=ada"   # in two terminals
npx wscat -c "wss://api.cactus.localhost/run/<project id>/prod/guess"
```

`wscat` may need `NODE_OPTIONS=--use-system-ca` to trust the local certificate.

### xray

`checkout` asks `price` and `stock` at the same time, and `stock` is slow. The X-ray shows it without
reading the code. Everything about calls is off by default, so turn it on for this project first.

```sh
cd sandbox/demo/xray
cactus deploy . --name xray
cactus settings set telemetry.debug_keep 15m --project xray
cactus invoke --debug dev checkout                 # twice: the first call starts cold
cactus invoke --debug dev "checkout?item=nothing"  # fails: the error and its stack
```

The environment is `dev` because debug calls are refused in `prod`. To keep past calls as well, start
the stack with `./run.sh --history`:

```sh
cactus settings set telemetry.calls_keep 24h --project xray
cactus settings set telemetry.logs_keep 24h --project xray
cactus settings set telemetry.traces_sample 100% --project xray
cactus invoke dev checkout
cactus logs --since 1h --level warning             # only 2 left
curl -H "Authorization: Bearer $CACTUS_TOKEN" \
  "$CACTUS_API/api/v1/telemetry/stats?project=<project id>"   # calls, errors, p50, p95, p99
```

More in [docs/observability.md](https://github.com/cactus-platform/cactus/blob/main/docs/observability.md).

### stress

```sh
cd sandbox/demo/stress
cactus deploy . --name stress
cactus invoke prod "primes?limit=5000000"
cactus invoke prod "memory?mb=200"
cactus invoke prod "burn?seconds=3"
cactus invoke prod "burn?seconds=40"   # answers 504 after 30s
```

### jobs

The last five projects need the [scheduler](https://github.com/cactus-platform/cactus/blob/main/docs/runs.md#the-scheduler). `run.sh` starts it when its
repository is next to this one.

```sh
cd sandbox/demo/jobs
cactus deploy . --name jobs
cactus invoke prod signup --data '{"email": "ada@example.com"}'     # one mail now, one in 30 seconds
cactus invoke prod signup --data '{"email": "flaky@example.com"}'   # works the second time
cactus invoke prod signup --data '{"email": "nobody"}'              # gives up after 3 attempts
cactus runs                                                         # what happened, and what waits
cactus runs show <id>                                               # every attempt
cactus logs --function alert
```

### shop-workflows

```sh
cd sandbox/demo/shop-workflows
cactus deploy . --name shop-workflows
cactus invoke prod order --data '{"order": "o-1", "amount": 50}'          # answers with the id of a run
cactus runs show <id>                                                     # its steps
cactus invoke prod order --data '{"order": "lost-1", "amount": 50}'       # cannot be shipped: refunded
cactus invoke prod order --data '{"order": "o-2", "amount": 5000}'        # waits for approval
cactus runs send <id> approval
cactus invoke prod quick_order --data '{"order": "o-3", "amount": 50}'    # the chain
cactus invoke prod careful_order --data '{"order": "o-4", "amount": 5000}'  # the function
cactus runs send <id> approval --data '{"ok": false}'                     # refused: refunded
```

While one waits, deploy again or restart the scheduler: it goes on where it was.

### webhooks

Like `greeter-with-secrets`, the first deploy fails until the secret is there.

```sh
cd sandbox/demo/webhooks
export GITHUB_SECRET=demo-secret-123456
cactus deploy . --name webhooks               # fails: GITHUB_SECRET is not set
cactus env set GITHUB_SECRET=$GITHUB_SECRET
cactus deploy .
./send.sh "$CACTUS_API/a/webhooks/prod/on_github" delivery-1
./send.sh "$CACTUS_API/a/webhooks/prod/on_github" delivery-1                      # the same run again
GITHUB_SECRET=wrong ./send.sh "$CACTUS_API/a/webhooks/prod/on_github"             # 401
cactus logs --function on_github
```

For the real one, give GitHub that address, the content type `application/json` and the secret. GitHub must be able to
reach it.

### jobs-go

```sh
cd sandbox/demo/jobs-go
cactus deploy . --name jobs-go
cactus invoke prod compare --data '{"first": "Rome", "second": "Lisbon"}'   # a workflow of two methods
cactus runs start Reports.Collect                                           # what the schedule does every hour
cactus runs start Reports.Collect --data '{"city": "Atlantis"}'             # fails twice, then Failed gets it
cactus logs --function Failed
```

### workflow-node

```sh
cd sandbox/demo/workflow-node
cactus deploy . --name workflow-node
cactus invoke prod trip --data '{"city": "Rome"}'
cactus invoke prod trip --data '{"city": "Atlantis"}'   # no hotel: the train is canceled
cactus invoke prod wish --data '{"city": "Oslo"}'       # a queue, 5 seconds later
cactus runs
```

## Limits

The Python demos install `cactuskit` from PyPI. Middlewares, `async def` functions and the 401 of
`auth` need version 0.4 there. `jobs`, `shop-workflows` and `webhooks` need the version after 0.6.0, with `queue`, `chain` and
`webhook`: until it is published, their functions do not start.
