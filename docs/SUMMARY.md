# Table of contents

* [Cactus](README.md)

## Get started

* [Concepts](get-started/concepts.md)
* [Install the CLI](get-started/install-cli.md)
* [Run Cactus locally](get-started/run-locally.md)
* [Your first function](get-started/first-function.md)
* [Your first deploy](get-started/first-deploy.md)

## Build functions

* [cactus.yaml](build/cactus-yaml.md)
* [Environments and secrets](build/environments-and-secrets.md)
* [Call functions](build/calling-functions.md)
* [Addresses](build/addresses.md)
* [Cache replies](cache.md)
* [Event streams and WebSockets](realtime.md)
* [Schedules, queues and webhooks](runs.md)
* [Workflows](workflows.md)

## Deploy

* [Releases, tags and previews](deploy/releases-and-aliases.md)
* [Deploy from Git](deploy/git.md)
* [Kubernetes on your machine](deploy/kubernetes-quickstart.md)
* [Install with Helm](deploy/helm.md)
* [Production checklist](deploy/production.md)
* [Upgrades and backups](deploy/upgrades-and-backups.md)

## Operate

* [Access control](access.md)
* [Watching calls](observability.md)
* [Settings](settings.md)
* [Troubleshooting](operate/troubleshooting.md)

## Architecture

* [Overview](architecture/overview.md)
* [Life of a deploy](architecture/life-of-a-deploy.md)
* [Life of a call](architecture/life-of-a-call.md)
* [Security boundaries](architecture/security.md)

## Components

* [All components](components/README.md)
  * [API](components/api.md)
  * [Source and build](components/source-and-build.md)
  * [Catalog](components/catalog.md)
  * [Serving](components/serving.md)
  * [Access and secrets](components/access-and-secrets.md)
  * [Settings and telemetry](components/settings-and-telemetry.md)
* [Repositories](components/repositories.md)

## Schemas

* [Postgres](schemas/postgres.md)
* [ClickHouse](schemas/clickhouse.md)
* [Other storage](schemas/storage.md)
* [Function specification](schemas/function-spec.md)

## Reference

* [CLI](reference/cli.md)
* [Terminal interface](reference/terminal-interface.md)
* [HTTP API](reference/http-api.md)
* [Errors](reference/errors.md)
* [Environment variables](reference/environment-variables.md)
* [Glossary](https://github.com/cactus-platform/cactus/blob/main/GLOSSARY.md)
* [Decision records](reference/decisions.md)
  * [Declare Node.js functions with a library](adr/0001-declare-node-functions-with-a-library.md)
  * [Strip types, do not bundle](adr/0002-strip-types-do-not-bundle.md)
  * [One cactuskit repository for every language](adr/0003-one-cactuskit-repository.md)
  * [Share behaviour, not syntax](adr/0004-share-behaviour-not-syntax.md)
  * [Middlewares run in the function's instance](adr/0005-middlewares-run-in-the-function.md)
  * [Give functions an identity instead of shared tokens](adr/0006-identities-instead-of-shared-tokens.md)
  * [Both projects agree to a call between them](adr/0007-both-projects-agree-to-a-call.md)
  * [Functions act for a user with a pass, never with the user's token](adr/0008-act-for-a-user-with-a-pass.md)
  * [Cactus stores attributes without interpreting them](adr/0009-attributes-are-not-interpreted.md)
  * [Code wins over cactus.yaml unless the file says override](adr/0010-code-wins-unless-overridden.md)
  * [Settings live in a table, and calls read a copy](adr/0011-settings-in-a-table-read-from-the-store.md)
  * [A cached function sees only what the cache tells apart](adr/0012-cached-functions-see-only-what-the-cache-tells-apart.md)
  * [What may be lost has a Redis of its own](adr/0013-a-store-of-its-own-for-what-may-be-lost.md)
  * [A WebSocket is a series of calls, unless it is stateful](adr/0014-a-websocket-is-a-series-of-calls.md)
  * [ClickHouse keeps the history of calls, and is optional](adr/0015-clickhouse-keeps-the-history-of-calls.md)
  * [Calls are observed in place, off by default, and dropped under load](adr/0016-calls-are-observed-in-place-and-dropped-under-load.md)
  * [The pass carries the trace](adr/0017-the-pass-carries-the-trace.md)
  * [Every attempt to deploy is recorded, and a rollback moves the alias](adr/0018-every-attempt-to-deploy-is-recorded.md)
  * [Stages are environments in an order, and promotion reuses the release](adr/0019-stages-promote-one-release.md)
  * [Triggers start a function, destinations receive its result](adr/0020-triggers-start-destinations-receive.md)
  * [One decorator for functions and classes](adr/0021-one-decorator-for-functions-and-classes.md)
  * [A function changes with the files it uses](adr/0022-a-function-changes-with-the-files-it-uses.md)
  * [The scheduler decides when, the API decides whether and how](adr/0023-the-scheduler-decides-when.md)
  * [Runs are delivered at least once](adr/0024-runs-are-delivered-at-least-once.md)
  * [Functions share no memory](adr/0025-functions-share-no-memory.md)
  * [A workflow is a graph or code](adr/0026-two-ways-to-write-a-workflow.md)
  * [A domain belongs to who can change its DNS](adr/0027-an-own-domain-is-proven-in-the-dns.md)
  * [Webhooks are checked by the platform and become Runs](adr/0028-webhooks-are-checked-by-the-platform.md)
