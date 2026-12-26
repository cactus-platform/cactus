---
description: How a deploy reaches users, and how to go back.
---

# Releases, tags and previews

Every deploy creates an immutable release and points an [alias](../get-started/concepts.md#three-kinds-of-alias) at it.

| You do | Cactus does |
|---|---|
| `cactus deploy` | builds, then moves the main environment |
| promote, or roll back | moves the environment, without building |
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

Every deploy is recorded with its source, its commit and its result. A rollback serves the release of an earlier one again, without
building:

```sh
curl -X POST -H "Authorization: Bearer $CACTUS_TOKEN" \
  "$CACTUS_API/api/v1/repositories/$PROJECT/environments/prod/rollback"
```

It goes to the last successful deploy with another release. To choose one, send `{"deployment": "<id>"}` with an id from
`GET /repositories/{id}/deployments`. A rollback is a deploy too: a second one brings back what you left.

Code, visibility, scopes, settings of `cactus.yaml` and the names of variables come back. The **values** of secrets do not: they are
always the current ones. If a variable is missing by now, the rollback is refused and nothing changes.

It is also refused while a deploy to that environment is running, since that one would undo it. Tags never change, and previews follow
their pull request, so neither can be rolled back. The next push to the branch deploys as usual: revert the commit as well.

{% hint style="info" %}
Deploys from before Cactus recorded them are not listed. To go back to one, deploy the earlier code again.
{% endhint %}

## Promote

With [stages](../build/cactus-yaml.md#stages), a release that works in one environment can go to the next as it is: the same images,
with the variables of the target.

```sh
curl -X POST -H "Authorization: Bearer $CACTUS_TOKEN" -d '{"from": "staging", "deployment": "<id>"}' \
  "$CACTUS_API/api/v1/repositories/$PROJECT/environments/prod/promote"
```

`deployment` is what `staging` serves, from `GET /repositories/{id}/environments`. If it serves something else by then, the promotion is
refused, so that you never promote what you have not seen. It takes `project.deploy` on the target and `environment.get` on the source.

{% hint style="info" %}
`cactus deploy` puts the code in the main environment, whatever branch you are on.
{% endhint %}

## Limits of a deploy

- An upload is 10 MiB at most.
- A build may take 15 minutes.
