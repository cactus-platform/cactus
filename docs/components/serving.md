---
description: The module serve, which matches calls to functions and runs instances.
---

# Serving

[Life of a call](../architecture/life-of-a-call.md) shows the order of the steps.

| Package | Role |
|---|---|
| `endpoint` | the route table of a release, and the form of events and results |
| `invoke` | everything around a call: alias, access, cache, limits, secrets, warm instances |
| `sandbox` | starts, reuses and stops instances |

## Routes

Routes come from the function's declaration, below its name. They are compiled once per release and kept in memory, which is safe because a release never changes.

## Sandboxes

| Provider | Starts | Chosen with |
|---|---|---|
| Docker | `docker run -i` | `CMAESTRO_SANDBOX=docker` |
| Pod | a pod, then `kubectl attach` | `CMAESTRO_SANDBOX=pod` |

Both speak the same protocol over standard input and output. The pool above them decides when to reuse an instance.

On Kubernetes, a pod left behind by an API that crashed can be removed by its label. This also stops the instances in use:

```sh
kubectl -n cactus-functions delete pod,secret -l cactus.dev/function=true
```

## Limits

| Limit | Default | Set in |
|---|---|---|
| calls at once per function | none | `resources.max_concurrency` |
| time of a call | 30s | `resources.timeout` |
| body and response | 1 MiB and 6 MiB | [settings](../settings.md) |
| open streams per function | 20 | settings |
