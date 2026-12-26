---
description: What is kept in S3, Redis, the store, OpenBao and the registry.
---

# Other storage

| Service | Key or path | Content |
|---|---|---|
| **S3**, bucket `platform.cmaestro` | below `artifacts` | uploaded archives, and the snapshots of changes |
| **S3**, bucket `cactus-registry` | | the registry's layers, with the Helm chart |
| **Redis** | `ingest:<project id>` | the status of the last build |
| | `hook:<provider>:<delivery>` | webhooks already received, for 24 hours |
| **Store** | `settings` | a copy of the settings |
| | `session:...` | sessions of WebSockets |
| | `xray:<invocation>`, `xray-trace:<trace>` | reports of debug calls |
| | `reply:...` | cached replies |
| **OpenBao**, KV version 2 | `<project id>/<environment>/<NAME>` | a secret, in the field `value` |
| | `<project id>/sync/webhook-secret` | the secret of the Git webhook |
| | `<project id>/sync/token` | the token to read the Git repository |
| **Registry** | `<project id>/<function>:h-<hash>` | the image of a function |
| | `cmaestro-python:3.12` | the Python base image |

The store must use `maxmemory-policy volatile-lru`. Everything in it may be lost.
