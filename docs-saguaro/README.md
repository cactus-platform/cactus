---
description: The cactus command line, its terminal interface, and the Go SDK they are built on.
---

# Saguaro

Saguaro is how people and programs work with [Cactus](https://docs.cactus.bluepelicansoft.com), the platform that runs functions. It is
[one repository](https://github.com/cactus-platform/saguaro) with three parts:

| Part | For |
|---|---|
| [Command line](cli/install.md) | `cactus`: deploy, call, watch and administer, by hand or in scripts |
| [Terminal interface](cli/terminal-interface.md) | `cactus ui`: the same on one screen |
| [Go SDK](sdk/get-started.md) | the client of the API that both are built on, for your own programs |

```sh
cactus login --api https://cactus.example.com    # asks for your token
cactus deploy                                    # uploads this directory and follows the build
cactus invoke prod 'hello?name=ada'
cactus logs -f
```

A web interface is planned.

## What it is not

- **It runs nothing.** It talks to a platform that exists. To start one, see [Run Cactus locally](https://docs.cactus.bluepelicansoft.com/get-started/run-locally) or
  [Install with Helm](https://docs.cactus.bluepelicansoft.com/deploy/helm).
- **It does not declare functions.** The [cactuskit](https://github.com/qerdinger/cactuskit) libraries do:
  see [Your first function](https://docs.cactus.bluepelicansoft.com/get-started/first-function).

What you may do depends on your [roles](https://docs.cactus.bluepelicansoft.com/operate/access) on the platform, not on the tool.
