---
description: The parts of Cactus, what each one stores, and why there is one API process.
---

# Architecture overview

Cactus is **one API process** with standard services around it. The process receives uploads, builds images, decides who may
call, and forwards calls to instances.

```mermaid
flowchart LR
  cli["CLI, SDK"] --> api
  gh["GitHub"] -->|webhook| api
  users["Callers"] -->|"/run, /call"| api

  api["Cactus API"]

  sch["Scheduler, optional"] <-->|"triggers, Runs"| api
  sch -->|"Runs"| pg
  api -->|"projects, releases, access"| pg[("Postgres")]
  api -->|"build status"| rd[("Redis")]
  api -->|"cache, sessions, settings"| st[("Store<br/>(Redis)")]
  api -->|"sources"| s3[("SeaweedFS<br/>(S3)")]
  api -->|"secrets"| bao[("OpenBao")]
  api -.->|"history, optional"| ch[("ClickHouse")]

  api -->|"docker build"| bld["Builder"]
  bld -->|"push"| reg["Registry"]
  api -->|"start, attach"| fn["Function instances"]
  fn -.->|"pull"| reg
  reg -->|"on Kubernetes"| s3
```

## Three jobs in one process

| Job | When | Pages |
|---|---|---|
| **Build** | on a deploy | [Life of a deploy](life-of-a-deploy.md) |
| **Serve** | on a call | [Life of a call](life-of-a-call.md) |
| **Administer** | `/api/v1/...` | [HTTP API](../reference/http-api.md) |

Each job is a set of Go modules without HTTP or database code of their own. The API connects them. See [Components](../components/README.md).

## Where functions run

`CMAESTRO_SANDBOX` chooses:

| | `docker` (default) | `pod` |
|---|---|---|
| An instance is | a container on the API's Docker | a pod in `cactus-functions` |
| Used by | `run.sh` | the Helm chart |
| Networks enforced by | Docker networks | NetworkPolicy |

In both cases the API talks to the instance through its **standard input and output**, not over a network. This is how a function without any network
still answers.

## What may be lost

State is placed by what happens when it disappears:

- **Must survive:** Postgres, SeaweedFS and OpenBao.
- **May be lost:** the store. Without it nothing is cached, settings are read from Postgres, and WebSockets that are not `stateful` are
  refused. Other calls go on.
- **In the memory of the API:** idle instances, open WebSockets, and the last lines of logs. This is why there is one replica.

## The scheduler

An optional second program decides when [Runs](../runs.md) begin: schedules, queues, retries and the steps of [workflows](../workflows.md). It has a schema of its own in the
same Postgres, reads the triggers from the API every 15 seconds, and has the API execute each Run. It never starts an instance and
never reads a secret. The Kafka manifests in `cmaestro-setup` are not used.

## Decisions

The reasons behind the design are in the [decision records](../reference/decisions.md).
