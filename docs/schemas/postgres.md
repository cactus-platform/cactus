---
description: Every table that Cactus keeps in Postgres.
---

# Postgres

The API creates and completes these tables when it starts. Identifiers are UUIDs stored as `text`, and times are `timestamptz`. `PK` is the primary key,
`UQ` a unique index.

Most links between tables are kept by the code, not by foreign keys: the only constraint in the database is `artifacts.repository_id`.

{% hint style="warning" %}
The tables are internal and can change with any version. Use the [HTTP API](../reference/http-api.md) from other programs.
{% endhint %}

The [scheduler](../runs.md#the-scheduler) has tables of its own in the schema `scheduler`: `schedules`, `runs`, `attempts`, `steps` and `events`. Runs hold inputs and
results for 30 days.

## Projects

```mermaid
erDiagram
  repositories ||--o{ artifacts : "uploads"
  repositories ||--o| project_bindings : "is bound to"
  repositories ||--o{ changes : "source of"
```

**`repositories`**: the projects.

| Column | Type | About |
|---|---|---|
| `id` | text, PK | the project id |
| `name` | text, UQ | |
| `status` | text | |
| `created_at`, `updated_at` | time | |

**`artifacts`**: uploaded archives.

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `repository_id` | text, FK | |
| `name`, `path` | text | `path` is unique, and is the object in S3 |
| `revision`, `hash`, `format`, `status` | text | |
| `size` | bigint | bytes |
| `created_at`, `updated_at` | time | |

**`changes`**: immutable copies of source code.

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `tenant_id` | text | the zero UUID today |
| `project_id`, `hash` | text, UQ together | the same content is recorded once |
| `kind` | text | `zip` or `git` |
| `ref`, `sha` | text | of a commit |
| `size` | bigint | |
| `snapshot_key` | text | the object in S3 |
| `created_at` | time | |

**`project_bindings`**: the Git repository of a project.

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `repository_id` | text, UQ | the project |
| `provider`, `owner`, `name` | text, UQ together | |
| `created_at`, `updated_at` | time | |

**`domains`**: the [domains](../build/addresses.md) that projects say are theirs.

| Column | Type | About |
|---|---|---|
| `project_id`, `host` | uuid, text, PK together | one verified row per host |
| `environment` | text | where it leads |
| `token` | text | what the TXT record has to say |
| `verified_at` | time | empty until then: the domain leads nowhere |
| `created_by`, `created_at` | text, time | |

## Catalog

```mermaid
erDiagram
  catalog_functions ||--o{ catalog_function_versions : "function_id"
  changes ||--o{ catalog_function_versions : "change_id"
  changes ||--o{ catalog_releases : "change_id"
  catalog_releases ||--o{ catalog_aliases : "release_id"
```

All of them also have `tenant_id` and `region`.

**`catalog_functions`**

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `project_id`, `name` | text, UQ together | |
| `created_at`, `updated_at` | time | |

**`catalog_function_versions`**

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `function_id`, `content_hash` | text, UQ together | |
| `change_id` | text | |
| `image`, `digest` | text | |
| `spec` | text, JSON | the [specification](function-spec.md) |
| `created_at` | time | |

**`catalog_releases`**

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `project_id`, `change_id` | text | |
| `version_ids` | text, JSON | list of versions |
| `env` | text, JSON | variables per environment: plain values and references, never secrets |
| `created_at` | time | |

**`catalog_aliases`**

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `project_id`, `name` | text, UQ together | |
| `kind` | text | `env`, `tag` or `preview` |
| `release_id` | text | |
| `expires_at` | time | previews only |
| `updated_at` | time | |

**`deployments`**: every attempt to deploy, since Cactus records them.

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `project_id`, `number` | text, bigint, UQ together | numbers of a project start at 1 |
| `alias`, `kind` | text | what it changes; empty when it failed before that was known |
| `source` | text | `upload`, `git`, `rollback` or `promotion` |
| `ref`, `commit`, `dirty` | text, text, boolean | for an upload, what the client says |
| `from_id` | text | the deployment that a rollback or a promotion took its release from |
| `status` | text | `building`, `ready` or `failed` |
| `reason`, `diagnostics`, `output` | text | why it failed, and the last 64 KiB of the build |
| `release` | text | the CRN of a release |
| `changed`, `unchanged` | text | names of its functions, compared with what the alias served before |
| `settings`, `stages`, `main` | text | from its `cactus.yaml` |
| `made_by` | text | who began it |
| `started_at`, `finished_at` | time | |

**`source_files`**: the files of uploads, so that the next one only sends what changed. A file goes after 30 days without an upload that has it.

| Column | Type | About |
|---|---|---|
| `project_id`, `hash` | text, PK together | SHA-256 of the content. Projects do not share files |
| `data` | bytea | |
| `used_at` | time | the last upload that had it |

**`function_builds`**: images that exist, so that none is built twice.

| Column | Type | About |
|---|---|---|
| `repository`, `hash` | text, PK together | |
| `digest` | text | |
| `created_at` | time | |

## Access

**`access_users`**: `id` (PK), `name` (UQ), `email`, `created_at`, `disabled_at`

**`access_groups`**: `id` (PK), `name` (UQ), `created_at`

**`access_memberships`**: `group_id` and `user_id` (PK together)

**`access_role_assignments`**

| Column | Type | About |
|---|---|---|
| `id` | text, PK | |
| `holder` | text | a user or a group |
| `is_group` | boolean | which of the two |
| `role` | text | |
| `resource` | text | a [pattern](../access.md#patterns) |
| `project` | text | of the pattern, to clean up after a project |
| `created_at` | time | |

**`access_personal_tokens`**: `id` (PK), `user_id`, `name`, `hash` (UQ), `prefix`, `created_at`, `expires_at`, `last_used_at`, `revoked_at`

**`access_project_limits`**: `project_id` (PK), `allow` (scopes with spaces between them), `updated_at`

**`api_tokens`**: tokens for programs. `id` (PK), `tenant_id`, `name`, `hash` (UQ), `prefix`, `scopes` (`admin`, `deploy`, `logs`, `invoke`, with
commas), `project_id` (the zero UUID means every project), `created_at`, `expires_at`, `last_used_at`, `revoked_at`

`hash` is the SHA-256 of a token. The token itself is not stored.

## Settings

**`settings`**

| Column | Type | About |
|---|---|---|
| `project` | text, PK | empty for the whole platform |
| `layer` | text, PK | `platform`, `file` (from `cactus.yaml`), `project` or `max` |
| `key` | text, PK | |
| `value` | text | |
| `updated_by`, `updated_at` | text, time | |
