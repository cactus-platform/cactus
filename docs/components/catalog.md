---
description: The module catalog, which records functions, versions, releases and aliases.
---

# Catalog

`catalog` knows what exists, and what each name serves.

```mermaid
erDiagram
  PROJECT ||--o{ FUNCTION : has
  FUNCTION ||--o{ VERSION : "is built as"
  CHANGE ||--o{ VERSION : produces
  CHANGE ||--o{ RELEASE : produces
  RELEASE }o--o{ VERSION : contains
  ALIAS }o--|| RELEASE : "points at"
  PROJECT ||--o{ ALIAS : has
```

## Rules

- Versions and releases never change.
- A `tag` alias never moves. An `env` alias moves on each deploy. A `preview` alias moves and expires.
- Publishing the same content again reuses the version.
- A function keeps its identity through a rename when the code says so, with `renamed_from` or `id`.

Moving an alias is one write. This is why a deploy takes effect at once and cannot be half done.

## Identifiers

Module `id` defines the Cactus Resource Name, or CRN:

```text
crn:cactus:<service>:<region>:<tenant>:<type>/<uuid>
```

Names can change, and a CRN never does. Region is empty and the tenant is the zero UUID today: Cactus has **no tenants yet**, only projects.

Tables: [Postgres](../schemas/postgres.md#catalog).
