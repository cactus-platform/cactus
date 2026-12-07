# Demo projects

Small projects to try the platform with. Start the local stack first (`./run.sh` at the
repository root), then in another terminal, from the repository root:

```sh
export CACTUS_API=https://api.cactus.localhost CACTUS_TOKEN=$(cat .cactus-dev/admin-token)
(cd cli && go build -o ../bin/cactus ./cmd/cactus)
export PATH="$PWD/bin:$PATH"
```

| Project | Shows |
|---|---|
| `hello-world` | one GET and one POST function, logs |
| `text-tools` | several functions, input checks, error statuses |
| `greeter-with-secrets` | environment variables and a secret |
| `slugify` | a dependency from `requirements.txt` |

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

## Limits

The demos use only what the published `cactuskit` (0.2.0) offers: `cactuize`, `ApiMethod`,
`HttpStatus` and `make_res`. Controllers, `entries=[...]` and `Resources` exist in the
cactuskit repository but are not released, so a function using them fails to start.
