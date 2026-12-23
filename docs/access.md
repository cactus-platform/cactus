# Access control

> **Proposed, not built yet.** This describes the design. The decisions behind it are in
> [ADR 0006 to 0010](adr), and the terms are in the [glossary](../GLOSSARY.md).

Every check answers one question: may this **identity** do this **action** on this **resource**? If
nothing allows it, the answer is no.

## Where the checks happen

```mermaid
flowchart LR
  user["User or API token"] --> gw
  fnA["Function A"] -->|"pass"| gw
  fnA -->|"pass"| api

  subgraph cactus["Cactus API process"]
    gw["Gateway<br/>/run/..."]
    api["Platform API<br/>/api/v1/..."]
    engine{{"Decision engine"}}
    gw -->|"may it invoke?"| engine
    api -->|"may it do this action?"| engine
  end

  engine --> store[("Users, groups, role assignments,<br/>limits, active releases")]
  gw -->|"only if allowed"| fnB["Function B"]
```

A **pass** is what a function shows to prove which function it is and, when it serves a person, for whom.
[The pass](#the-pass) describes it.

The engine is a package with no HTTP or database code of its own. The gateway asks it after routing and
before starting an instance, so a refused call costs no cold start.

## Calling a function

```mermaid
flowchart TD
  start(["Call to a function"]) --> pub{"Is the target public?"}
  pub -->|yes| ok(["Allowed"])
  pub -->|no| who{"Who is calling?"}
  who -->|"nobody Cactus knows"| no(["Refused: 404"])
  who -->|"user or API token"| right{"Right to invoke<br/>this function?"}
  right -->|yes| ok
  right -->|no| no
  who -->|function| same{"Same project?"}
  same -->|yes| near{"Visibility is project, same environment,<br/>or a pattern matching the caller?"}
  same -->|no| listed{"Does a pattern of its<br/>visibility match the caller?"}
  listed -->|no| no
  listed -->|yes| scope{"Within the caller's<br/>scopes and limit?"}
  scope -->|no| no
  scope -->|yes| pass
  near -->|no| no
  near -->|yes| pass{"Acting for a user?"}
  pass -->|no| ok
  pass -->|yes| right
```

A refusal looks exactly like a missing route, so it does not reveal that the function exists.

| `visibility` | Who may call |
|---|---|
| `public` (default) | anyone |
| `project` | functions of the same project and environment |
| `private` | no function |
| a pattern: `**`, `v1/*`, `**/prod`, `cactus-mcpizer/prod/mcp` | the functions it matches |
| a list of the last three kinds | any of them; `private` stands alone |

Users and API tokens with the right to invoke a function can call it at any level.

## Using the platform API

```mermaid
flowchart TD
  start(["Action on a resource"]) --> who{"Who is calling?"}
  who -->|"nobody Cactus knows"| no401(["Refused: 401"])
  who -->|"user or API token"| right{"Does one of their roles<br/>include it?"}
  who -->|function| scope{"In its scopes?"}
  scope -->|no| no(["Refused: 403"])
  scope -->|yes| limit{"Within its<br/>project's limit?"}
  limit -->|no| no
  limit -->|yes| pass{"Acting for a user?"}
  pass -->|yes| right
  pass -->|no| read{"Only reads?"}
  read -->|yes| ok(["Allowed"])
  read -->|no| no
  right -->|yes| ok
  right -->|no| no
```

When a function acts for a user, the result is what the function's scopes, its project's limit and the
user's rights have in common:

| Scopes | Limit | User | Delete `text-tools`? |
|---|---|---|---|
| owner of everything | everything | viewer | no: the user may not |
| owner of everything | viewer of everything | owner of `text-tools` | no: the limit |
| viewer of everything | everything | owner of `text-tools` | no: the scopes |
| owner of everything | everything | owner of `text-tools` | yes |

## Acting for a user

```mermaid
sequenceDiagram
  autonumber
  actor U as User
  participant G as Cactus gateway
  participant F as Function
  participant A as Cactus API
  U->>G: Request with X-Cactus-Token (personal token)
  G->>G: Check the token, then remove it
  G->>F: Request with a pass naming this function and this user
  F->>A: Action, with the pass
  A->>A: Scopes, limit and user's rights, looked up now
  alt all of them allow it
    A-->>F: Result
  else one of them does not
    A-->>F: Refused, with the reason
  end
  F-->>U: Answer
```

## What is stored

```mermaid
erDiagram
  USER ||--o{ MEMBERSHIP : has
  GROUP ||--o{ MEMBERSHIP : has
  USER ||--o{ PERSONAL_TOKEN : creates
  USER ||--o{ ROLE_ASSIGNMENT : receives
  GROUP ||--o{ ROLE_ASSIGNMENT : receives
  ROLE_ASSIGNMENT }o--|| ROLE : gives
  PROJECT ||--|| LIMIT : "is capped by"
  PROJECT ||--o{ FUNCTION_VERSION : contains
  ROLE_ASSIGNMENT {
    string role
    string resource "project/environment/function"
  }
  PERSONAL_TOKEN {
    string hash
    time expires_at
    time revoked_at
  }
  FUNCTION_VERSION {
    list visibility
    list scopes
    json attributes
  }
```

A role assignment goes to one user or one group. Visibility, scopes and attributes belong to
the function version, so a rollback brings back the access rules of that release too.

## Which setting wins

Strongest first:

```mermaid
flowchart LR
  a["functions.name<br/>override"] --> b["defaults<br/>override"] --> c["code"] --> d["functions.name<br/>default"] --> e["defaults<br/>default"] --> f["Cactus's own<br/>value"]
```

Lists such as `scopes` are replaced as a whole. `attributes` are merged key by key.

## Threats considered

| Someone tries to | What stops it |
|---|---|
| give their function more rights by pushing code | the project's limit, set outside the repository |
| call production from a pull request preview | previews have no scopes, and patterns never match them |
| use a function to do what they may not do themselves | the user's rights are checked as well |
| keep a user's token after a call | functions receive a pass, never the token |
| pass a token along by accident | Cactus removes `X-Cactus-Token` before any function runs |
| get the access of a deleted project by reusing its name | names are resolved to permanent ids at deploy |
| call a protected function through an old tag | a tag also applies the rules of the current `prod` release |
| find out which private functions exist | a refusal looks like a missing route |

**Not covered:**

- A function that acts for a user can use that user's rights, within its scopes and limit, until the
  pass expires. If it deliberately gives its pass to someone else, they can do the same until then. This
  is why the limit is an admin's decision and why a pass is short.

## The pass

Cactus creates one pass per call and sends it to the function inside the call.

| Field | Content |
|---|---|
| function | permanent id (CRN) of the function, and its environment |
| user | the user the call is made for, or nothing |
| invocation | id of the call, so logs can be linked |
| expires | the call's time limit, plus a few seconds |
| signature | HMAC-SHA256 with a key only the API has |

It holds no permissions. The key comes from a new setting, `CMAESTRO_PASS_KEY`, with room for a previous
key so that it can be changed without refusing calls in progress.

```mermaid
flowchart LR
  gw["Gateway"] -->|"creates the pass"| ev["Call event<br/>field: identity"]
  ev --> shim["Shim"]
  shim -->|"current call only"| kit["cactuskit"]
  kit -->|"X-Cactus-Token"| next["Cactus API or<br/>another function"]
```

**Why not an environment variable?** An instance serves many calls, and a warm one lives for days. The
environment of a running process cannot be changed, so a short-lived token there would expire in place,
and a long-lived one would be a secret to protect. The call event already has an unused `identity`
field. It also has to change per call anyway, since each call can be for another user.

An older shim ignores the field. Its functions then call without a pass and are refused, which is the
safe way to fail.

User code does not handle the pass:

```python
from cactuskit import cactus

result = cactus.call("text-tools/prod/count", {"text": "hello"})
```

The helper adds the header, and only for the address of Cactus itself, never for another host.

## Reaching Cactus from a function

Functions run without a network by default. `network: full` opens the internet, but the Kubernetes
policy deliberately excludes the cluster's own addresses, the Cactus API among them. So neither value
lets a function call Cactus reliably.

A third value, `network: cactus`, allows the Cactus API and nothing else. A function that only talks to
Cactus then needs no internet access at all.

| `network` | Internet | Cactus API |
|---|---|---|
| `isolated` (default) | no | no |
| `cactus` (new) | no | yes |
| `full` | yes | yes (new) |

- **Kubernetes:** a network policy from function pods to the API's pods, on its port only.
- **Docker:** a network shared with the API only. When the API runs directly on the host, as in local
  development, this needs a test first: a container may not resolve `api.cactus.localhost`.
- Functions receive the address in `CACTUS_API`.

## Actions and roles

`x` marks what a role includes. All names start with `cactus.v1.`.

| Action | viewer | invoker | logReader | deployer | owner | Route today |
|---|---|---|---|---|---|---|
| `project.list` | x | | | x | x | `GET /repositories` |
| `project.get` | x | | | x | x | `GET /repositories/{id}` |
| `project.create` | | | | | | `POST /repositories` |
| `project.update` | | | | x | x | `PATCH /repositories/{id}` |
| `project.deploy` | | | | x | x | `POST /repositories`, with source |
| `project.delete` | | | | | x | `DELETE /repositories/{id}` |
| `binding.get` | x | | | x | x | `GET /bindings/{id}` |
| `binding.set` | | | | | x | `PUT /bindings/{id}` |
| `environment.list` | x | | | x | x | `GET /repositories/{id}/environments` |
| `environment.get` | x | | | x | x | new |
| `environment.retire` | | | | | x | `DELETE /env/{project}/{env}` |
| `variable.list` | x | | | x | x | `GET /env/{project}/{env}` |
| `variable.get` | x | | | x | x | new |
| `variable.set` | | | | x | x | `PUT /env/{project}/{env}/{name}` |
| `variable.delete` | | | | x | x | `DELETE /env/{project}/{env}/{name}` |
| `function.list` | x | | | x | x | new |
| `function.get` | x | | | x | x | new |
| `function.invoke` | | x | | x | x | `/run/...` |
| `log.read` | | | x | x | x | `GET /logs`, and a new one without a stream |

- `project.create` is assigned for the whole platform, not through a project role. Whoever creates a
  project becomes its owner.
- Users, groups, tokens, role assignments and limits need the platform role `admin`. No scope exists for
  them, so no function can touch them, even for an admin.
- Lists return only what the caller may see, instead of being refused.

### Tokens that exist today

They keep their exact behaviour, through roles that cannot be assigned to anyone else:

| Scope today | Keeps |
|---|---|
| `admin` | everything |
| `deploy` | all project, binding, environment and variable actions above, except `project.delete` |
| `logs` | `log.read` |
| `invoke` | `function.invoke`. It does nothing today, so tokens that already have it gain access to protected functions. |

A project-restricted token stays restricted. An unrestricted one still sees every project.

## Patterns

A pattern has three parts: project, environment, function. It is completed before it is compared:

| Written | Means | Matches `text-tools/prod/count`? |
|---|---|---|
| `*` | `*/*/*` | yes |
| `text-tools` | `text-tools/*/*` | yes |
| `text-tools/*` or `text-tools/**` | `text-tools/*/*` | yes |
| `**/prod` | `*/prod/*` | yes |
| `*/prod/count` | itself | yes |
| `**/dev` | `*/dev/*` | no |
| `text-tools/pr*` | refused at deploy | |

`**/prod` never matches a function called `prod` in another environment. Parts without a wildcard are
resolved to permanent ids at deploy. An unknown name fails the deploy.

## Package layout

```mermaid
flowchart TD
  subgraph new["New"]
    access["access<br/>engine, patterns, roles"]
    pass["access/pass<br/>create and check"]
  end
  subgraph changed["Changed"]
    api["cmaestro-api<br/>routes, users, groups, limits"]
    gateway["gateway"]
    invoke["serve/invoke"]
    config["source/projectconfig"]
    lookup["build/lookup<br/>3 analyzers"]
    shims["build/factory<br/>3 shims"]
    pipe["pipeline"]
    core["core<br/>models, repositories"]
    cli["cli"]
  end
  api --> access
  invoke --> access
  gateway --> pass
  api --> pass
  pipe --> config
  pipe --> lookup
  pipe --> access
  api --> core
  cli -->|HTTP| api
```

`access` imports only `id/crn`. The API gives it the data through small interfaces, as `invoke` already
does with `Aliases` and `Versions`.

| Package | Change |
|---|---|
| `access` | new: decides, and says why |
| `serve/invoke` | asks the engine right after `table.Match`, before `instance` |
| `cmaestro-api/internal/auth` | keeps token checking; `Require` and its variants ask the engine |
| `cmaestro-api/internal/api/gateway` | reads and removes `X-Cactus-Token`, creates the pass |
| `source/projectconfig` | `visibility`, `scopes`, `attributes`, `precedence`, `network: cactus` |
| `pipeline` | applies the order of settings, resolves names, reports warnings |
| `build/lookup` | the same settings from code, descriptions, and an explicit `warm=0` |
| `core` | the tables below |

## Tables

Added to the existing automatic migration. Nothing existing is renamed or removed.

| Table | Columns that matter |
|---|---|
| `users` | id, name, email, disabled_at |
| `groups` | id, name |
| `memberships` | user, group |
| `role_assignments` | user or group, role, project, environment, function (empty means all) |
| `project_limits` | project, list of `action@resource` |
| `function_attributes` | function version, path, value; index on path |
| `api_tokens` (exists) | new column: user. Empty for tokens created before |

Visibility, scopes and the description are part of the function's `spec`, already stored as
JSON with each version. Attributes are there too; `function_attributes` is a copy that can be searched.

## At deploy

```mermaid
sequenceDiagram
  autonumber
  participant D as Developer
  participant P as Pipeline
  participant L as Analyzer
  participant E as access
  participant C as Catalog
  D->>P: cactus deploy
  P->>L: Read the code, without running it
  L-->>P: Settings, attributes, description, parameters
  P->>P: Combine with cactus.yaml, by precedence
  P->>E: Check patterns, resolve names, compare with the limit
  alt an error
    E-->>D: File, line and reason. Nothing is deployed
  else only warnings
    P->>C: Store the version and publish the release
    C-->>D: Deployed, with values overridden and warnings
  end
```

| Problem | Result |
|---|---|
| unknown action, role, project or function | error |
| wildcard in an action, or inside a name | error |
| two values for one attribute path | error |
| value computed in code | error |
| scope beyond the limit | warning, refused in use |
| `visibility` covers every project's functions | warning |
| `cactus.yaml` opens access that the code keeps closed | warning |

## Speed

A public function without a token skips the engine's lookups entirely. Otherwise:

| Data | Changes when | Kept in memory |
|---|---|---|
| visibility, scopes | a release is published | with the route table, which is already cached per release |
| rights, groups, limits | an admin acts | yes, dropped as soon as the API changes them |
| tokens | created or revoked | no: one indexed read, as today |

The chart runs one API replica, so dropping memory at once is enough. **With several replicas, the
others must be told**, for example through Redis, or a removed right would linger there.

## When something fails

| Failure | Behaviour |
|---|---|
| database unreachable during a check | refused, 503. Never allowed by default |
| `CMAESTRO_PASS_KEY` missing | the API does not start, as with the admin token |
| pass expired during a long call | the next request is refused, 401 |
| user disabled during a call | the next request is refused |
| `CMAESTRO_AUTH=disabled` | everything is allowed, for local development only |

Every refusal is logged with the invocation, who asked, the action, the resource and the rule that
refused. `cactus access check` gives the same answer without trying:

```text
$ cactus access check --user ada --as cactus-mcpizer/prod/mcp project.delete text-tools
refused: ada is viewer on text-tools (group backend), project.delete needs owner
```

## Building it

```mermaid
flowchart LR
  s1["1. Engine"] --> s2["2. Existing API<br/>uses it"]
  s1 --> s3["3. cactus.yaml"]
  s3 --> s4["4. cactuskit and<br/>analyzers"]
  s4 --> s5["5. Pass and<br/>network: cactus"]
  s5 --> s6["6. Function calls<br/>are checked"]
  s2 --> s7["7. Users and groups"]
  s6 --> s8["8. Acting for<br/>a user"]
  s7 --> s8
  s8 --> s9["9. Limits, new routes,<br/>openapi.json"]
  s9 --> m["MCPizer"]
```

Each step can be released alone. Until step 6, `visibility` other than `public` fails the deploy, so
nobody believes a function is protected before it is.

| Level | What is tested |
|---|---|
| engine | one table of cases: identity, action, resource, expected answer and reason |
| contract | the same declaration gives the same settings in Python, Node.js, Go and `cactus.yaml` |
| existing API | today's token tests, unchanged |
| whole platform | a script in `devtools/smoke`: two projects, three users, a preview and a revoked token |

## Open points

1. **Several API replicas** need a way to announce changed rights.
2. **Local development:** reaching the API from a container, to test before step 5.
