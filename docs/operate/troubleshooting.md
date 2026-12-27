---
description: Find out why something does not work, from the symptom.
---

# Troubleshooting

## A deploy fails

`cactus deploy` says why. For an earlier deploy, or one that came from a push:

```sh
cactus deployments                # find its number
cactus deployments show 48        # the reason, and the end of the output of the build
```

The API's log has everything: `kubectl -n cactus logs deploy/cactus-api | grep ingest`, or the terminal of `run.sh`.

| It says | Do |
|---|---|
| `environment cannot be resolved: "prod" needs [API_KEY]` | `cactus env set API_KEY`, then deploy again |
| `error [CFG...]`, `[PY...]`, `[JS...]` or `[GO...]` | fix the line it names; see [errors](../reference/errors.md#deploy-errors) |
| `pipeline failed: build ...` | the image did not build. The output says why, often a dependency that does not install |
| `dependency manifest ... is not supported` | Python needs a `requirements.txt` |

## A new version is worse

```sh
cactus rollback                   # prod serves the version before again, without building
```

## A call fails

| Answer | Look at |
|---|---|
| 404 `route_not_found` | `cactus list` for the exact name. In Go it starts with a capital. Then `visibility`: a refusal looks the same |
| 404 `alias_not_found` | whether a deploy to that environment ever succeeded, or the preview expired |
| 401 | `auth` of the function, or an expired token |
| 429 | `max_concurrency`, or the limits of [streams and WebSockets](../settings.md) |
| 500 | `cactus logs --function <name>` |
| 502 | whether the instance can start: memory, image, quota |
| 504 | the function's `timeout` |

```sh
cactus access check --user ada function.invoke shop/prod/report   # who may, and why not
cactus invoke --debug dev hello                                   # every step of one call
```

Debug calls are [off by default](../observability.md#debug-calls-and-x-rays), and refused in `prod`.

## A function cannot reach the internet

It has no network unless you set `network: full`. For Cactus itself, set `network: cactus`.

## A changed secret has no effect

New instances get it within `env.refresh`, 30 seconds by default. Code that copies the value at import keeps the old one until its instance ends.

## The first call is slow

That is a cold start. Load less when the module is imported, or keep an instance with `warm: 1`.

## A Git push does nothing

See [Deploy from Git](../deploy/git.md#when-nothing-happens).

## Local stack

| Message | Do |
|---|---|
| `openbao did not become ready` | start the proxy with `portless proxy start`. In a `git worktree`, use an ordinary clone |
| `... is already in use` | another `run.sh` is running |
| secrets are gone | the local OpenBao keeps them in memory: set them again |

## Kubernetes

| Symptom | Likely cause | Check |
|---|---|---|
| API pod in `CreateContainerConfigError` | OpenBao is not initialized yet | logs of the job `cactus-openbao-bootstrap-<n>` |
| functions in `ImagePullBackOff` | nodes cannot reach `localhost:30500` | the registry's NodePort Service |
| functions with secrets stopped working after a month | the API's OpenBao token expired | [renew it](../deploy/production.md#openbao) |
| new functions do not start | the quota is used up | `kubectl -n cactus-functions describe quota` |
| builds cannot download packages | the builder has no way out | the NetworkPolicy in `cactus-build` |

More are in the [chart's reference](https://github.com/cactus-platform/cactus/blob/main/deploy/helm/cactus/docs/architecture.md#troubleshooting).
