---
description: The modules access and secrets.
---

# Access and secrets

## `access`

One question: may this identity do this action on this resource? The module answers with yes or no **and the reason**. It has no HTTP and no
database, so its rules are tested as a table.

| Package | Role |
|---|---|
| `access` | actions, roles, patterns, visibility, the decision |
| `access/pass` | signs and checks what a function shows to prove who it is |

It is asked from two places: the gateway, before a function runs, and the middleware of `/api/v1`. The rules are explained in
[Access control](../access.md).

## `secrets`

`secrets/envconn` finds the values of variables through **connectors**:

| Connector | Reads | Paths |
|---|---|---|
| `default` | the platform's OpenBao, KV version 2 | `<project id>/<environment>/<NAME>` |
| `github` | Actions variables of the bound repository | by name |

A deploy checks that each reference resolves, and keeps no value. The values are read when an instance starts. The connector's version of each value is part
of the instance's key, so a changed secret leads to new instances.

A project cannot name a path of another project.
