---
description: What each module of the platform does, and which one to open.
---

# Components

The [cactus](https://github.com/cactus-platform/cactus) repository is a Go workspace with one module per directory. The modules hold
the rules and know nothing of HTTP or SQL; `cmaestro-api` connects them to the world.

```mermaid
flowchart TD
  api["cmaestro-api"] --> pipeline
  api --> serve
  api --> access
  api --> settings
  pipeline --> source
  pipeline --> build
  api --> catalog
  serve --> catalog
  serve --> access
  serve --> secrets
  serve --> insight
  serve --> settings
```

| Module | Role | Page |
|---|---|---|
| `cmaestro-api` | HTTP, authentication, storage, wiring | [API](api.md) |
| `source` | changes, `cactus.yaml`, Git events | [Source and build](source-and-build.md) |
| `build` | finds functions, renders and builds images | [Source and build](source-and-build.md) |
| `pipeline` | runs those steps in order | [Source and build](source-and-build.md) |
| `catalog` | functions, versions, releases, aliases | [Catalog](catalog.md) |
| `serve` | routes, instances, calls | [Serving](serving.md) |
| `access` | who may do what | [Access and secrets](access-and-secrets.md) |
| `secrets` | finds values of variables | [Access and secrets](access-and-secrets.md) |
| `settings` | numbers that change while Cactus runs | [Settings and telemetry](settings-and-telemetry.md) |
| `insight` | logs, measurements of calls | [Settings and telemetry](settings-and-telemetry.md) |
| `id` | permanent identifiers | [Catalog](catalog.md#identifiers) |

## Other directories

| Directory | About |
|---|---|
| `deploy` | the Helm chart and the k3d quickstart |
| `cmaestro-registry/dockerfiles` | the Python base image |
| `cmaestro-setup` | plain manifests of the backing services. The chart replaces them |
| `cmaestro-ingest` | an early parser. The API does not use it |
| `devtools` | the local stack, the CLI download and the smoke test |
| `sandbox/demo` | [demo projects](https://github.com/cactus-platform/cactus/tree/main/sandbox/demo) |

Code in other places is under [Repositories](repositories.md).
