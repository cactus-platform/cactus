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
| `stress` | memory, CPU and the 30s timeout |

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

### stress

```sh
cd sandbox/demo/stress
cactus deploy . --name stress
cactus invoke prod "primes?limit=5000000"
cactus invoke prod "memory?mb=200"
cactus invoke prod "burn?seconds=3"
cactus invoke prod "burn?seconds=40"   # answers 504 after 30s
```

## Limits

The Python demos install `cactuskit` from PyPI. Middlewares, `async def` functions and the 401 of
`auth` need version 0.4 there.
