# Access control

The decisions behind this are in [decision records](reference/decisions.md) 0006 to 0010, and the terms are in the
[glossary](https://github.com/cactus-platform/cactus/blob/main/GLOSSARY.md).

## In practice

```sh
cactus user create ada
cactus user token ada --name laptop            # shown once; ada uses it as CACTUS_TOKEN
cactus group create backend && cactus group add backend ada
cactus role give --group backend deployer shop # or shop/dev, or a function: shop/dev/count
cactus role give --user ada creator            # may create projects, and owns the ones created
cactus limit set assistant 'cactus.role.viewer@*'
cactus access check --user ada project.delete shop
```

`cactus me` shows your own rights, and `cactus me token` makes another token for yourself.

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
| pass a token along by accident | Cactus removes `X-Cactus-Token`, and an `Authorization` header holding a Cactus token, before any function runs |
| get the access of a deleted project by reusing its name | names are resolved to permanent ids at deploy |
| call a protected function through an old tag | a tag also applies the rules of the current `prod` release, unless `prod` no longer has the function |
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

An image built before this ignores the field. Its functions then call without a pass and are refused,
which is the safe way to fail.

User code does not handle the pass:

```python
from cactuskit import cactus

result = cactus.call("text-tools/prod/count", {"text": "hello"})
```

The helper adds the header, and only for the address of Cactus itself, never for another host. It uses
`POST /call/{project}/{environment}/{function}`, whose body is the function's input, whatever routes
the function declares. `cactus.call("count", ...)` means the same project and environment.

## Reaching Cactus from a function

Functions run without a network by default. `network: cactus` lets them reach the Cactus API, whose
address they get in `CACTUS_API`.

| `network` | Internet | Cactus API |
|---|---|---|
| `isolated` (default) | no | no |
| `cactus` | no | yes |
| `full` | yes | yes |

- **Kubernetes:** a network policy goes from function pods to the API's pods, on its port only.
- **Docker:** `CMAESTRO_FUNCTIONS_NETWORK` names a network that leads only to the API. Without it, as
  in local development, the API runs on the host and Docker cannot separate the two: functions with
  `network: cactus` **also reach the internet**. The API warns about it when it starts.

## Actions and roles

`x` marks what a role includes. All names start with `cactus.v1.`.

| Action | viewer | invoker | logReader | deployer | owner | Route |
|---|---|---|---|---|---|---|
| `project.list` | x | | | x | x | `GET /repositories` |
| `project.get` | x | | | x | x | `GET /repositories/{id}` |
| `project.create` | | | | | | `POST /repositories` |
| `project.update` | | | | x | x | `PATCH /repositories/{id}`, and changes to its domains |
| `project.deploy` | | | | x | x | `POST /repositories`, with source; `POST …/environments/{environment}/rollback` and `/promote` |
| `project.delete` | | | | | x | `DELETE /repositories/{id}` |
| `binding.get` | x | | | x | x | `GET /bindings/{id}` |
| `binding.set` | | | | | x | `PUT /bindings/{id}`, `DELETE /bindings/{id}` |
| `environment.list` | x | | | x | x | `GET /repositories/{id}/environments`, `GET /repositories/{id}/deployments` |
| `environment.get` | x | | | x | x | `GET /repositories/{id}/environments/{env}` |
| `environment.retire` | | | | | x | `DELETE /env/{project}/{env}` |
| `variable.list` | x | | | x | x | `GET /env/{project}/{env}` |
| `variable.get` | x | | | x | x | `GET /env/{project}/{env}/{name}`, without the value |
| `variable.set` | | | | x | x | `PUT /env/{project}/{env}/{name}` |
| `variable.delete` | | | | x | x | `DELETE /env/{project}/{env}/{name}` |
| `function.list` | x | | | x | x | `GET /functions` |
| `function.get` | x | | | x | x | `GET /functions/{project}/{env}/{function}` |
| `function.invoke` | | x | | x | x | `/run/...` and `/call/...` |
| `log.read` | | | x | x | x | `GET /logs`, `GET /logs/lines` without a stream, debug calls, `GET /telemetry/xray`, and the output of failed builds |
| `telemetry.read` | | | x | x | x | the calls, traces, sums, usage and map under `GET /telemetry` |

- `project.create` is for the whole platform: the role `creator` gives it. A user who creates a project
  becomes its owner. To let a function create projects, name the action in its scopes and in the limit
  of its project: no project role includes it.
- Users, groups, tokens, role assignments and limits need the platform role `admin`. No scope exists for
  them, so no function can touch them, even for an admin.
- Lists return only what the caller may see. `GET /functions` also shows functions that the caller has
  the right to invoke, and `callable` says whether a call would be accepted.

### Tokens that exist today

They keep their exact behaviour, through roles that cannot be assigned to anyone else:

| Scope today | Keeps |
|---|---|
| `admin` | everything |
| `deploy` | all project, binding, environment and variable actions above, except `project.delete` |
| `logs` | `log.read`, `telemetry.read` |
| `invoke` | `function.invoke`. It does nothing today, so tokens that already have it gain access to protected functions. |

A project-restricted token stays restricted, and still cannot list projects. An unrestricted one sees
every project.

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

## Where the code is

| Package | Part |
|---|---|
| `access` | decides, and says why. No HTTP, no database |
| `access/pass` | creates and checks passes |
| `serve/invoke` | asks right after routing, before an instance starts |
| `cmaestro-api/internal/auth` | turns a token or a pass into a caller; middleware for the API |
| `cmaestro-api/internal/people` | users, groups, role assignments, personal tokens, limits |
| `cmaestro-api/internal/api/gateway` | `/run` and `/call`; removes tokens from requests |
| `source/projectconfig`, `pipeline` | settings, their order, names to ids, warnings |
| `build/lookup`, `build/factory` | the settings in code, and the shims that hand over the pass |

The tables start with `access_` and are created by the automatic migration. Visibility, scopes,
attributes and the description are part of the function's `spec`, stored as JSON with each version.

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

A call to a public function without a token needs no lookup at all. Visibility and scopes come with the
route table, which is kept in memory per release. Tokens, rights, groups and limits are read from the
database for each check, a few indexed reads: a removed right stops working at once, whatever the
number of API replicas.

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
refused: ada has no right to cactus.v1.project.delete on text-tools
```

## Tests

| Level | Where |
|---|---|
| engine | one table of cases in `access` |
| same settings in every language | the conformance program in `build/lookup` |
| API | `cmaestro-api/internal/auth` and `.../handlers/people` |
| everything, on real containers | `devtools/smoke/smoke.sh` |
