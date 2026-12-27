---
description: The JSON that describes a function, whatever its language.
---

# Function specification

Analyzers turn each declaration into this document. It is stored with the version, in `catalog_function_versions.spec`, and everything after the analyzer uses it
instead of the code.

```json
{
  "crn": "",
  "name": "hello",
  "controller": "",
  "file": "app.ts",
  "line": 3,
  "args": [{ "name": "name", "type": "string", "required": false }],
  "entries": [{ "kind": "http", "params": { "method": "GET", "path": "/" } }],
  "isolation": "pod",
  "network": "isolated",
  "optimize": "suggest",
  "resources": {}
}
```

| Field | About |
|---|---|
| `name`, `controller`, `prefix` | the name, and the class, group or controller type it is in |
| `file`, `line` | where it is declared |
| `description` | from its documentation |
| `args` | name, type and whether it is required |
| `entries` | the triggers: `http`, `websocket`, `cron`, `queue` or `webhook`, with their `params` |
| `retries`, `on_success`, `on_error` | [Runs](../runs.md) |
| `workflow` | a [workflow](../workflows.md): its `steps` and `output`, or `code`. One with steps has no image |
| `resources` | `cpu`, `memory`, `timeout`, `max_concurrency` |
| `warm` | instances kept alive |
| `network` | `isolated`, `cactus` or `full` |
| `cache`, `vary` | [caching](../cache.md) |
| `stateful` | one instance per WebSocket |
| `visibility`, `scopes` | [access](../access.md) |
| `attributes` | information for other projects |
| `auth`, `middlewares`, `middleware_groups` | names of functions that run around the handler |
| `id`, `renamed_from` | keep the identity through a rename |

`isolation` and `optimize` are reserved: they are recorded and have no effect yet. `inherited` names options that come from the class.

A method has the options of its class in it already.

`GET /api/v1/functions/{project}/{environment}/{function}` returns a function with its settings.
