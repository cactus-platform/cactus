---
description: Cactus turns functions in your code into isolated containers, and serves them over HTTP on your own machines.
---

# Cactus

Cactus turns functions written in Python, Node.js or Go into container images, and serves them over HTTP.
You run it yourself, on Docker or Kubernetes.

```python
from cactuskit import cactuize

@cactuize()
def hello(name: str = "world"):
    return {"hello": name}
```

```sh
cactus deploy . --name my-project
cactus invoke prod "hello?name=ada"      # {"hello": "ada"}
```

There is no Dockerfile to write and no route to register. Cactus reads the code without running it, builds
one image per function, and starts an instance when a call arrives.

## What you get

- **Isolation.** Each function runs in its own container, without a network unless it asks for one.
- **Environments, tags and previews.** Branches, Git tags and pull requests each get their own address.
- **Access control.** Functions have an identity. Users, groups and roles say what people may do.
- **More than request and response.** Cached replies, event streams and WebSockets.
- **Answers when something is wrong.** Logs, traces, metrics, and a full report of one call.

## Where to start

| You want to | Read |
|---|---|
| know the words used here | [Concepts](get-started/concepts.md) |
| try Cactus on your machine | [Run Cactus locally](get-started/run-locally.md), then [Your first function](get-started/first-function.md) |
| deploy to a Cactus that exists | [Install the CLI](get-started/install-cli.md), then [Your first deploy](get-started/first-deploy.md) |
| install Cactus for a team | [Install with Helm](deploy/helm.md) and the [production checklist](deploy/production.md) |
| understand or change Cactus itself | [Architecture](architecture/overview.md) and [Components](components/README.md) |

## Current limits

Cactus is young. Know these before you rely on it:

- The API runs as **one replica**. Live logs, open WebSockets and idle instances are in its memory.
- GitHub is the only Git provider.
- Some fields of `cactus.yaml` are accepted but do nothing yet. They are
  [listed](build/cactus-yaml.md#accepted-but-not-used-yet).
