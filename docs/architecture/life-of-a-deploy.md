---
description: From an upload or a push to a release that serves calls.
---

# Life of a deploy

```mermaid
sequenceDiagram
  autonumber
  participant D as CLI or GitHub
  participant A as API
  participant S as SeaweedFS
  participant B as Builder
  participant R as Registry
  participant P as Postgres
  D->>A: source archive, or a webhook
  A-->>D: accepted, the rest runs in the background
  A->>S: store the snapshot
  A->>P: record the change
  A->>A: read cactus.yaml, find the functions
  loop each function
    A->>A: render the build context, hash it
    alt that content was built before
      A->>P: reuse its digest
    else
      A->>B: docker build
      B->>R: push
    end
  end
  A->>P: save versions and a release
  A->>A: check that every variable resolves
  A->>P: move the alias
```

## The steps

| Step | Module | Stops the deploy when |
|---|---|---|
| Record the source as a change | `source/change` | the archive cannot be read |
| Read `cactus.yaml` | `source/projectconfig` | a field is unknown or invalid |
| Detect the language | `build/discovery` | there is no supported runtime |
| Find the functions | `build/lookup` | the code has a syntax error or an invalid declaration |
| Combine code and file | `pipeline` | access rules, cache or settings are invalid |
| Render a build context | `build/factory` | |
| Build and push | `build/imagebuild` | the build fails, such as for a missing dependency |
| Publish | `catalog` | two functions have the same name |
| Check the environment | `secrets/envconn` | a secret is missing |
| Move the alias | `catalog` | |

## The code is never run to read it

Analyzers parse the source: Python with its own `ast` module, Node.js with a JavaScript parser, Go with `go/parser`. A deploy therefore needs none of your
dependencies until the image is built. It is also why options must be written as plain values.

## What an upload sends

`cactus deploy` first sends the path and the hash of every file. The API answers which ones the project never had, and only those are
uploaded, together with the list. The API puts the whole archive together again, and everything after that is the same as for a full
upload. Files are kept for 30 days after their last use, and never shared between projects. Clients that send a whole archive go on working.

## Why a second deploy is quick

Every function has a **signature**: a hash of its files, its dependencies, its runtime, its shim and its settings. A function whose
signature exists already keeps its version, so nothing is built and its warm instances stay. The files, dependencies, runtime and
shim alone name the image, `h-<hash>`, so changing only `warm` gives a new version of the same image.

The files of a function are found by following its imports, without running anything:

| | In the signature, and in the image |
|---|---|
| Source files | those that the function imports, directly or not. For Go, whole packages |
| `cactus.yaml` | no: the settings of the function count instead |
| Everything else, such as `prices.json` or `requirements.txt` | always, since any function may read it |

An image has the files of its signature and no others. If Cactus missed one, the function fails to start instead of running old code.

Some code cannot be followed: `importlib` or `sys.path` in Python, `import(name)` in Node.js. Its functions then get the whole project,
and the deploy says so with `SRC101`. Name files that no import shows in [`source.include`](../build/cactus-yaml.md).

`cactus deploy --rebuild` builds every function again, to get a newer base image or newer versions of loosely pinned dependencies.

## What an image contains

| Language | Base | Runs |
|---|---|---|
| Python | `cmaestro-python:3.12`, published by the platform | a shim that loads one function |
| Node.js | the official Node.js image | a shim; TypeScript types are removed as it loads |
| Go | nothing (`scratch`) | one static program |

The **shim** loads the function, says that it is ready, then answers one call after the other.

## Failure

The alias moves last. A failure at any step leaves the running release untouched.
