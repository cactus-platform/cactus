---
description: The few words you need to read the rest of the documentation.
---

# Concepts

| Word | Meaning |
|---|---|
| **Project** | What you deploy: a directory of code, with an optional `cactus.yaml` |
| **Function** | One piece of that code, declared for Cactus. It has its own image, route and limits |
| **Instance** | A running copy of a function in one environment. It serves one call at a time |
| **Change** | An immutable copy of the source, from an upload or a Git commit |
| **Version** | One immutable build of one function |
| **Release** | The set of versions that one change produced |
| **Alias** | A name that points at a release: an environment, a tag or a preview |

## How they fit together

```mermaid
flowchart LR
  src["Source code"] --> ch["Change"]
  ch --> v1["Version of hello"]
  ch --> v2["Version of echo"]
  v1 --> rel["Release"]
  v2 --> rel
  prod(["prod<br/>environment"]) --> rel
  tag(["v1.4.0<br/>tag"]) --> rel
```

A deploy creates a new release, then moves an alias to it. Nothing that exists is modified, so calls in
progress are not disturbed. A function whose code and settings did not change keeps its version, and its image is not
built again.

## Three kinds of alias

| Kind | Example | Moves? | Ends? |
|---|---|---|---|
| environment | `prod` | on every deploy to it | when it is retired |
| tag | `v1.4.0` | never | never |
| preview | `preview/acme/shop/142` | on every push to the pull request | when the pull request closes, or after a time |

## Addresses

```text
https://<cactus>/run/<project id>/<alias>/<function>/<path>
```

The project id is permanent; its name can change. `cactus deploy` prints the id and keeps it in a file named `.cactus-project`.

## Cold and warm

The first call to a function starts an instance: a **cold start**. The instance then stays for a while, five
minutes by default, and later calls reuse it. `warm: 2` keeps two instances alive all the time.

The [full glossary](https://github.com/cactus-platform/cactus/blob/main/GLOSSARY.md) also says which words we avoid.
