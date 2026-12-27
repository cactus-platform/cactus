---
description: The repositories around Cactus, and what is ready.
---

# Repositories

| Repository | Role | State |
|---|---|---|
| [cactus](https://github.com/cactus-platform/cactus) | the platform: API, builds, serving, chart, this documentation | in use |
| [cmaestro-core](https://github.com/cactus-platform/cmaestro-core) | database models, and the clients of Postgres, Redis and S3 | in use, by the API |
| [saguaro](https://github.com/cactus-platform/saguaro) | the Go SDK of the API, the CLI and its terminal interface: [their guides](https://docs.cactus.bluepelicansoft.com/saguaro) | in use; a web interface is planned |
| [cactuskit](https://github.com/qerdinger/cactuskit) | libraries for Python, Node.js and Go, their guides, and the contract they share | in use |
| [mcpizer](https://github.com/cactus-platform/mcpizer) | offers functions, and Cactus itself, to assistants through MCP | in use, installed as an ordinary project |
| [cmaestro-scheduler](https://github.com/cactus-platform/cmaestro-scheduler) | decides when schedules, queues and retries run | optional, started next to the API |

## Which one to change

| To change | Go to |
|---|---|
| how a function is declared, or its helpers | `cactuskit`, starting with its contract |
| a command of the CLI | `saguaro` |
| a route of the API | `cactus`, then the SDK in `saguaro` |
| a table that already has a model in `cmaestro-core` | `cmaestro-core`, then its version in `cactus` |
| tables of access and settings | `cactus`, in `cmaestro-api/internal` |

## Work on Cactus

```sh
cd serve && go test ./...        # inside any module
devtools/smoke/smoke.sh          # everything, on real containers
```

The smoke test has its own names, ports and volumes, and removes them at the end. Commits follow
[Conventional Commits](https://www.conventionalcommits.org).
