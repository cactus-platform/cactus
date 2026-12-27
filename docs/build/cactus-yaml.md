---
description: Every field of cactus.yaml, its default, and which setting wins.
---

# cactus.yaml

The file is optional. It sits at the root of the project, and may also be called `cactus.yml` or `.cactuscfg`. An unknown
field fails the deploy, so typing mistakes do not pass silently.

## Example

```yaml
version: 1

environments:
  prod: { branch: main }
  staging: { branch: develop }

previews:
  enabled: true
  ttl: 72h
  env_from: staging

versions:
  tags: "v*"

defaults:
  resources: { memory: 256Mi, timeout: 10s }

functions:
  hello: { warm: 1 }

env:
  prod:
    GREETING: hello
    API_KEY: { secret: true }

settings:
  call.timeout: 20s
```

## Fields

| Field | Default | About |
|---|---|---|
| `version` | `1` | version of the format; only `1` exists |
| `runtime` | detected | such as `python3.12` or `node24` |
| `source.root` | `.` | where the code is, below the project |
| `source.include` | none | source files that every function gets besides those it imports, such as `plugins/*.py` or `plugins`. [Why](../architecture/life-of-a-deploy.md#why-a-second-deploy-is-quick) |
| `environments.<name>` | | see [environments](#environments) |
| `stages` | none | see [stages](#stages) |
| `previews` | off | see [previews](#previews) |
| `versions.tags` | none | pattern of the Git tags to publish, such as `v*` |
| `defaults` | | options for every function |
| `functions.<name>` | | options for one function |
| `env.<environment>.<NAME>` | | see [environments and secrets](environments-and-secrets.md) |
| `settings.<key>` | | the project's own value for a [setting](../settings.md) |

### Environments

| Field | About |
|---|---|
| `branch` | the branch that deploys here. May be a pattern such as `release-*` |
| `restricted` | `true` refuses [debug calls](../observability.md#debug-calls-and-x-rays). `prod` and `production` always are |

A name cannot be `preview`, nor have a `/` or a space. Two environments cannot have the same branch.

`cactus deploy` has no branch. It deploys to `prod` if that is declared or nothing is, and otherwise to the first
environment in alphabetical order.

### Stages

```yaml
environments: { dev: {}, staging: { branch: develop }, prod: { branch: main } }
stages: [dev, staging, prod]
```

The order in which a release goes through environments. Each must be declared, and comes once. What a stage serves can then be
[promoted](../deploy/releases-and-aliases.md#promote) to the next.

The order is the one of the last deploy to the main environment: to `prod` if that is declared, and otherwise to the first environment in
alphabetical order. A project that was never deployed there takes it from its last deploy to any environment.

### Previews

| Field | Default | About |
|---|---|---|
| `enabled` | `false` | build pull requests |
| `ttl` | `72h` | how long a preview lives after its last push |
| `env_from` | `staging` | the environment whose variables it uses. If you set it, the environment must be declared |

### Options of a function

Used under `defaults` and `functions.<name>`:

| Field | Default | About |
|---|---|---|
| `resources.memory`, `resources.cpu` | the platform's | such as `256Mi` and `500m` |
| `resources.timeout` | `call.timeout`, 30s | such as `5s` |
| `resources.max_concurrency` | no limit | calls at the same time; more get a 429 |
| `warm` | `0` | instances kept alive per environment, 16 at most |
| `network` | `isolated` | `isolated`, `cactus` or `full`; see [networks](../access.md#reaching-cactus-from-a-function) |
| `cache`, `vary` | none | see [caching](../cache.md) |
| `visibility` | `public` | who may [call it](../access.md#calling-a-function) |
| `scopes` | none | what it may do on Cactus |
| `attributes` | none | information for other projects |
| `precedence` | `default` | `override` makes this block win over the code |

A function of a class (Python), a group (Node.js) or a controller type (Go) is named `Class.method`. Middlewares are declared in code only.

## Which value wins

Code wins over `cactus.yaml`, unless a block says `precedence: override`. Strongest first:

1. `functions.<name>` with `override`
2. `defaults` with `override`
3. the code
4. `functions.<name>`
5. `defaults`
6. Cactus's own value

```yaml
functions:
  hello:
    precedence: override      # wins over what the decorator says
    resources: { timeout: 3s }
```

A deploy warns about every value of the code that is overridden this way. `attributes` are merged key by key; lists are
replaced whole.

## Accepted, but not used yet

These pass validation and change nothing today:

| Field | Note |
|---|---|
| `project` | the name comes from `--name` or `cactus project edit` |
| `routing`, `environments.*`: `domain`, `routing` | a deploy warns: [domains](addresses.md) are given with `cactus domain add` |
| `environments.*`: `debug`, `entries`, `optimize` | |
| `previews.entries` | |
| `isolation`, `optimize` | instances are always containers or pods |
| `network: scoped` or `none` | behave as `isolated` |

`env_connectors` of the types `openbao` and `vault` are different: a variable that uses one **fails the deploy**, because the
API does not connect to them yet. The type `github` works.
