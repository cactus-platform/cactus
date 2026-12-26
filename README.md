# cactus-maestro

Cactus On Kube - Maestro is a concept for turning decorated functions into Kubernetes-ready workloads. The goal is to ingest source files, validate function metadata, build an execution graph, package each function into its own container image, and expose selected functions through a scheduler-driven entrypoint.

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
export GH_TOKEN=...            # reads github.com/cactus-platform/cmaestro-core (private)
./deploy/quickstart.sh         # k3d cluster + the whole platform at https://api.cactus-k8s.localhost
./deploy/quickstart.sh down    # removes it
```

On any other cluster, install the Helm chart in `deploy/helm/cactus`; see its
[README](deploy/helm/cactus/README.md) for the values, exposing the API and using your own
Postgres, Redis, S3 or OpenBao.

## Flow

### 1. Ingest source code

The system starts by ingesting a project in Python, Node.js or Go. In Python:

```py
from cactuskit import ApiMethod, ApiProtocol, HttpStatus, cactuize

@cactuize()
def simple_entrypoint():
    return f"Hello World from {simple_entrypoint}"

@cactuize(
    auth=authenticate,
    protocol=ApiProtocol.HTTP,
    method=ApiMethod.GET,
)
def entrypoint(name):
    return HttpStatus.HTTP_CUSTOM(201), {
        "content": f"Hello {name}",
    }
```

In TypeScript, which needs no build step:

```ts
import { cactuize } from "cactuskit";

export const entrypoint = cactuize({ method: "POST" }, ({ name }: { name: string }) =>
  Response.json({ content: `Hello ${name}` }, { status: 201 }),
);
```

And in Go:

```go
//cactus:function
func Entrypoint(ctx context.Context, in Input) (Output, error) { ... }
```

Each language has a guide in [cactuskit](https://github.com/qerdinger/cactuskit). The words used in
this project are in the [glossary](GLOSSARY.md), and its decisions in [docs/adr](docs/adr).

### 2. Validate configuration

Validate each `cactuize` declaration before any further processing. If validation fails, stop immediately and return a structured error.

Example response:

```json
{
  "status": "error",
  "message": "ln. 5: error [XXX]: why it does not work"
}
```

### 3. Parse and build a graph

Parse each function, determine how functions relate to one another, and build a dependency graph that includes:

- direct dependencies
- helpers
- environment variables
- other runtime inputs

### 4. Encapsulate

Build a dedicated Docker image for each function. The image should be created from the graph produced by the parser and then pushed to the local Docker registry.

### 5. Expose as an entrypoint

Only functions decorated with `@cactuize` are exposed.

If `protocol` and `method` are not provided, the default configuration is:

```json
{
  "protocol": "HTTP",
  "protocol_cfg": {
    "method": "GET"
  }
}
```

If `protocol` and `method` are provided, those values are used as-is.

### 6. Schedule execution

Once a decorated function is registered as an entrypoint, it becomes publicly reachable. A request to that entrypoint publishes an event containing details such as the path, function name, and arguments.

Scheduler workers consume those events and handle execution:

1. Verify that the function exists.
2. Verify that the target node has enough resources.
3. Launch the correct image as a pod on the cluster.
4. Wait for the pod to finish.
5. Return the output as the response body.

## Repositories

| Repository | Role |
| --- | --- |
| **cactus** | This repository: API, build pipeline, deployment |
| [core](https://github.com/cactus-platform/core) | Shared models, repositories, services and storage clients (`cmaestro-core`, private) |
| [saguaro](https://github.com/cactus-platform/saguaro) | SDK of the API, the `cactus` command line, and later the TUI and the web platform |
| [scheduler](https://github.com/cactus-platform/scheduler) | Consumes invocation events and runs functions as pods (early foundation) |
| [cactuskit](https://github.com/qerdinger/cactuskit) | Libraries for Python, Node.js and Go, their guides, and the contract they share |
| [website](https://github.com/cactus-platform/website) | Marketing site (Next.js) |

## Modules in this repository

This is a Go workspace (`go.work`), one module per directory.

| Module | Purpose |
| --- | --- |
| `cmaestro-api` | HTTP API, auth and ingest hooks |
| `cmaestro-ingest` | Parses source files and validates `cactuize` declarations |
| `cmaestro-registry` | Image registry and per-language Dockerfiles |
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

Copy `.env.template` to `.env` to configure the services. Modules depend on
`github.com/cactus-platform/cmaestro-core`, which is private: set
`GOPRIVATE=github.com/cactus-platform/*` and make sure Git can authenticate.

## License

[MIT](LICENSE)
