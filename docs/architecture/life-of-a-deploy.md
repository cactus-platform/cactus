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

## Why a second deploy is quick

Everything that goes into an image is rendered to files and hashed. The hash is the image's tag, `h-<hash>`. If the same hash was
built before for that function, the build is skipped. The version also depends on the settings of the function, so changing only
`warm` gives a new version of the same image.

## What an image contains

| Language | Base | Runs |
|---|---|---|
| Python | `cmaestro-python:3.12`, published by the platform | a shim that loads one function |
| Node.js | the official Node.js image | a shim; TypeScript types are removed as it loads |
| Go | nothing (`scratch`) | one static program |

The **shim** loads the function, says that it is ready, then answers one call after the other.

## Failure

The alias moves last. A failure at any step leaves the running release untouched.
