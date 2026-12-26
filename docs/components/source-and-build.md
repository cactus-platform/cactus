---
description: The modules source, build and pipeline, which turn code into images.
---

# Source and build

[Life of a deploy](../architecture/life-of-a-deploy.md) shows the order of the steps. This page says where each one lives.

## `source`

| Package | Role |
|---|---|
| `change` | an immutable, hashed copy of the source, from a ZIP or a commit. The same content is recorded once |
| `projectconfig` | parses, checks and merges [`cactus.yaml`](../build/cactus-yaml.md) |
| `projectsync` | turns webhooks into neutral events, and decides what each means: deploy, release, preview or nothing |

A new Git provider is one more `projectsync.Controller`, with a fetcher and a status reporter.

## `build`

| Package | Role |
|---|---|
| `discovery` | which language, version and dependency file |
| `lookup` | finds the functions and gives a [specification](../schemas/function-spec.md) that is the same for every language |
| `factory` | writes the Dockerfile and the shim for one function |
| `imagebuild` | builds and pushes, unless the content was built before |

| Language | Detected by | Dependencies |
|---|---|---|
| Python | `.py` files or a dependency file at the root | `requirements.txt` |
| Node.js | `package.json` | `package.json`. If it has any, `package-lock.json` is required too |
| Go | `go.mod` | `go.mod` |

`lookup/testdata/conformance` holds one set of cases that every analyzer must pass.

## `pipeline`

Runs the steps, and combines the code's options with the file's. Its messages have a code such as `CFG130`; see
[errors](../reference/errors.md#deploy-errors).

## Add a language

It takes a detector, an analyzer, a factory adapter with its shim, and a library. The
[guide](https://github.com/qerdinger/cactuskit/blob/main/docs/adding-a-runtime.md) is in cactuskit.
