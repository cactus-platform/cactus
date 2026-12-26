---
description: How a deploy reaches users, and how to go back.
---

# Releases, tags and previews

Every deploy creates an immutable release and points an [alias](../get-started/concepts.md#three-kinds-of-alias) at it.

| You do | Cactus does |
|---|---|
| `cactus deploy` | builds, then moves the main environment |
| push a branch mapped to an environment | builds, then moves that environment |
| push a tag that matches `versions.tags` | builds, then creates a tag that never changes |
| open or update a pull request, with previews on | builds, then creates or moves its preview |
| close or merge the pull request | removes the preview |
| delete a branch or a tag | nothing: retire an environment yourself |

The last three need a [bound repository](git.md).

## When the new release takes over

The alias moves only after every image is built and every variable is found. Until then, and when something fails, the old
release serves. Calls in progress finish on the version they started with. An open WebSocket moves to the new version at its next message,
unless it is `stateful`.

With `warm`, new instances start when the release goes live.

## Go back

There is no rollback command. Deploy the earlier code again:

```sh
git checkout v1.3.0
cactus deploy
```

Functions that have been built before with the same content are not built again, so this is quick. For a Git deploy, revert the
commit and push.

Visibility, scopes and the names of variables come back with the old code. The **values** of secrets do not: they are
always the current ones.

{% hint style="info" %}
`cactus deploy` puts the code in the main environment, whatever branch you are on.
{% endhint %}

## Limits of a deploy

- An upload is 10 MiB at most.
- A build may take 15 minutes.
