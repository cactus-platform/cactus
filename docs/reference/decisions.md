---
description: Why Cactus is the way it is, one decision per page.
---

# Decision records

Each page records one decision, with its reasons and what was given up.

| | Decision |
|---|---|
| 0001 | [Declare Node.js functions with a library](../adr/0001-declare-node-functions-with-a-library.md) |
| 0002 | [Strip types, do not bundle](../adr/0002-strip-types-do-not-bundle.md) |
| 0003 | [One cactuskit repository for every language](../adr/0003-one-cactuskit-repository.md) |
| 0004 | [Share behaviour, not syntax](../adr/0004-share-behaviour-not-syntax.md) |
| 0005 | [Middlewares run in the function's instance](../adr/0005-middlewares-run-in-the-function.md) |
| 0006 | [Give functions an identity instead of shared tokens](../adr/0006-identities-instead-of-shared-tokens.md) |
| 0007 | [Both projects agree to a call between them](../adr/0007-both-projects-agree-to-a-call.md) |
| 0008 | [Functions act for a user with a pass, never with the user's token](../adr/0008-act-for-a-user-with-a-pass.md) |
| 0009 | [Cactus stores attributes without interpreting them](../adr/0009-attributes-are-not-interpreted.md) |
| 0010 | [Code wins over cactus.yaml unless the file says override](../adr/0010-code-wins-unless-overridden.md) |
| 0011 | [Settings live in a table, and calls read a copy](../adr/0011-settings-in-a-table-read-from-the-store.md) |
| 0012 | [A cached function sees only what the cache tells apart](../adr/0012-cached-functions-see-only-what-the-cache-tells-apart.md) |
| 0013 | [What may be lost has a Redis of its own](../adr/0013-a-store-of-its-own-for-what-may-be-lost.md) |
| 0014 | [A WebSocket is a series of calls, unless it is stateful](../adr/0014-a-websocket-is-a-series-of-calls.md) |
| 0015 | [ClickHouse keeps the history of calls, and is optional](../adr/0015-clickhouse-keeps-the-history-of-calls.md) |
| 0016 | [Calls are observed in place, off by default, and dropped under load](../adr/0016-calls-are-observed-in-place-and-dropped-under-load.md) |
| 0017 | [The pass carries the trace](../adr/0017-the-pass-carries-the-trace.md) |
| 0018 | [Every attempt to deploy is recorded, and a rollback moves the alias](../adr/0018-every-attempt-to-deploy-is-recorded.md) |
| 0019 | [Stages are environments in an order, and promotion reuses the release](../adr/0019-stages-promote-one-release.md) |
| 0020 | [Triggers start a function, destinations receive its result](../adr/0020-triggers-start-destinations-receive.md) |
| 0021 | [One decorator for functions and classes](../adr/0021-one-decorator-for-functions-and-classes.md) |
| 0022 | [A function changes with the files it uses](../adr/0022-a-function-changes-with-the-files-it-uses.md) |
| 0023 | [The scheduler decides when, the API decides whether and how](../adr/0023-the-scheduler-decides-when.md) |
| 0024 | [Runs are delivered at least once](../adr/0024-runs-are-delivered-at-least-once.md) |
| 0025 | [Functions share no memory](../adr/0025-functions-share-no-memory.md) |
| 0026 | [A workflow is a graph or code](../adr/0026-two-ways-to-write-a-workflow.md) |
| 0027 | [A domain belongs to who can change its DNS](../adr/0027-an-own-domain-is-proven-in-the-dns.md) |
| 0028 | [Webhooks are checked by the platform and become Runs](../adr/0028-webhooks-are-checked-by-the-platform.md) |
