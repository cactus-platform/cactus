# Cactus

Cactus turns functions written in Python, Node.js or Go into container images, and serves them over HTTP
on your own Docker or Kubernetes.

## Documentation

| | |
| --- | --- |
| [Get started](docs/get-started/run-locally.md) | run Cactus locally, write a function, deploy it |
| [cactus.yaml](docs/build/cactus-yaml.md) | every field |
| [Deploy](docs/deploy/helm.md) | Helm, Git, production, backups |
| [Architecture](docs/architecture/overview.md) | how it works, [components](docs/components/README.md) and [schemas](docs/schemas/postgres.md) |
| [Reference](docs/reference/cli.md) | CLI, [HTTP API](docs/reference/http-api.md), [errors](docs/reference/errors.md) |

[docs/SUMMARY.md](docs/SUMMARY.md) lists every page. GitBook publishes `docs` as `gitbook-docs.yaml` says. The pages
about the command line and the Go SDK are in [saguaro](https://github.com/cactus-platform/saguaro/tree/main/docs).

## Run it locally

```sh
portless proxy start   # once (https://portless.sh)
./run.sh               # backing services + API at https://api.cactus.localhost
```

`./run.sh down` stops the services and keeps their data; `./run.sh reset` deletes it.
In another terminal, the CLI, which lives in
[saguaro](https://github.com/cactus-platform/saguaro), uses the admin token the script generated:

```sh
export CACTUS_API=https://api.cactus.localhost CACTUS_TOKEN=$(cat .cactus-dev/admin-token)
$(devtools/cli.sh) help   # downloads it to bin/cactus
```

Manage projects with `cactus project list|create|edit|delete` and see what one serves with
`cactus list`. The API docs are at <https://api.cactus.localhost/docs>; paste a token in
**Authorize** to try the calls.

Settings of a function can be declared in code or in `cactus.yaml`, where code wins:

```yaml
defaults: { resources: { timeout: 10s } }
functions:
  hello: { warm: 2, resources: { memory: 256Mi } }
```

`warm: N` (16 at most) keeps N instances per environment alive, so calls do not wait for a cold
start. They are started when a release goes live, replaced when they die, and use their memory all
the time. Tags and previews are not kept warm.

Functions are public by default. `visibility: project`, `private` or a list of callers closes them, and
`scopes` say what a function may do on Cactus. Users, groups and roles say what people may do. See
[access control](docs/access.md).

What calls did can be [watched](docs/observability.md): logs, traces, metrics, and the X-ray of one
call. Replies can be [cached](docs/cache.md), and functions can send [event streams and serve
WebSockets](docs/realtime.md). Timeouts, sizes and limits are [settings](docs/settings.md), for the
platform or one project.

OpenBao runs in dev mode, so secrets set with `cactus env set` are lost when it restarts.
The end-to-end test is `devtools/smoke/smoke.sh`; it can run next to `run.sh`.

## Run it on Kubernetes

```sh
export GH_TOKEN=...            # reads github.com/cactus-platform/cmaestro-core
./deploy/quickstart.sh         # k3d cluster + the whole platform at https://api.cactus-k8s.localhost
./deploy/quickstart.sh down    # removes it
```

On any other cluster, install the Helm chart in `deploy/helm/cactus`; see its
[README](deploy/helm/cactus/README.md) for the values, exposing the API and using your own
Postgres, Redis, S3 or OpenBao.

## How it works

A deploy finds the functions in the source without running it, builds one image for each, and points an
environment such as `prod` at the new release. A call finds the function, checks who may call it, and
runs it in an instance: a container, or a pod on Kubernetes.

In Python:

```py
from cactuskit import ApiMethod, HttpStatus, cactuize

@cactuize(method=ApiMethod.POST)
def greet(name: str):
    return HttpStatus.HTTP_CUSTOM(201), {"content": f"Hello {name}"}
```

In TypeScript, which needs no build step:

```ts
import { cactuize } from "cactuskit";

export const greet = cactuize({ method: "POST" }, ({ name }: { name: string }) =>
  Response.json({ content: `Hello ${name}` }, { status: 201 }),
);
```

And in Go:

```go
//cactus:function method=POST
func Greet(ctx context.Context, in Input) (Output, error) { ... }
```

Each language has a guide in [cactuskit](https://github.com/qerdinger/cactuskit). The words used in
this project are in the [glossary](GLOSSARY.md), and its decisions in [docs/adr](docs/adr).

## Repositories

| Repository | Role |
| --- | --- |
| **cactus** | This repository: API, build pipeline, deployment |
| [cmaestro-core](https://github.com/cactus-platform/cmaestro-core) | Shared models, repositories, services and storage clients |
| [saguaro](https://github.com/cactus-platform/saguaro) | SDK of the API, the `cactus` command line, and later the TUI and the web platform |
| [cmaestro-scheduler](https://github.com/cactus-platform/cmaestro-scheduler) | Would run functions from events (early foundation, not used yet) |
| [cactuskit](https://github.com/qerdinger/cactuskit) | Libraries for Python, Node.js and Go, their guides, and the contract they share |
| [website](https://github.com/cactus-platform/website) | Marketing site (Next.js) |

## Modules in this repository

This is a Go workspace (`go.work`), one module per directory.

| Module | Purpose |
| --- | --- |
| `cmaestro-api` | HTTP API, auth and ingest hooks |
| `cmaestro-ingest` | An early parser, which the API does not use |
| `cmaestro-registry` | Dockerfile of the Python base image |
| `build` | Discovery, lookup and image building for each function |
| `pipeline` | Orchestrates ingest to build |
| `catalog` | Catalog of published functions |
| `serve` | Entrypoint exposure and invocation |
| `source` | Project config, sync and change tracking |
| `settings` | Numbers that change while Cactus runs, and their defaults |
| `secrets` | Environment/secret connector (OpenBao) |
| `id` | Resource identifiers (`crn`) |
| `insight` | Telemetry |
| `cmaestro-setup` | Kubernetes manifests for the backing services |
| `deploy` | Helm chart and the k3d quickstart |
| `devtools` | Local dev tooling and the end-to-end smoke test |

## Development

```sh
go test ./...                 # run inside a module directory, e.g. cd serve
devtools/smoke/smoke.sh       # end-to-end test (stop run.sh first)
```

`run.sh` sets every variable the API needs; they are
[listed here](docs/reference/environment-variables.md). After changing a route of the API, update the
committed OpenAPI document:

```sh
cd cmaestro-api && UPDATE_OPENAPI=1 go test ./internal/api/transport/http -run OpenAPIFile
```

## License

[MIT](LICENSE)
