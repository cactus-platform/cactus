# cactus-maestro

Cactus On Kube - Maestro is a concept for turning decorated functions into Kubernetes-ready workloads. The goal is to ingest source files, validate function metadata, build an execution graph, package each function into its own container image, and expose selected functions through a scheduler-driven entrypoint.

## Run it locally

```sh
portless proxy start   # once (https://portless.sh)
./run.sh               # backing services + API at https://api.cactus.localhost
```

`./run.sh down` stops the services and keeps their data; `./run.sh reset` deletes it.
In another terminal, the CLI uses the admin token the script generated:

```sh
export CACTUS_API=https://api.cactus.localhost CACTUS_TOKEN=$(cat .cactus-dev/admin-token)
cd cli && go run ./cmd/cactus help
```

Manage projects with `cactus project list|create|edit|delete` and see what one serves with
`cactus list`. The API docs are at <https://api.cactus.localhost/docs>; paste a token in
**Authorize** to try the calls.

OpenBao runs in dev mode, so secrets set with `cactus env set` are lost when it restarts.
The end-to-end test is `devtools/smoke/smoke.sh` (stop `run.sh` first).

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

The system starts by ingesting a file, such as a Python module.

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

## Core Components

### Cactus

This [Repository](https://github.com/cactus-platform/cactus)

### Cactus Core

Core components [Repository](https://github.com/cactus-platform/cmaestro-core) contains shared libs:

- Database Connections (/storage)
- Database Helpers (/dbutil)
- Models (/models)
- Repositories (/repositories)

### Cactus Scheduler

Scheduler API [Repository](https://github.com/cactus-platform/cmaestro-scheduler)  