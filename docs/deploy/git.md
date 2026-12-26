---
description: Deploy on push, publish tags, and preview pull requests from GitHub.
---

# Deploy from Git

GitHub tells Cactus about each push. Cactus downloads that commit, builds it, and reports back as a commit status. GitHub is
the only provider today.

Cactus must be reachable from the internet for this, at an address with TLS.

## 1. Say what deploys where

In the `cactus.yaml` of the repository, at its root:

```yaml
version: 1
environments:
  prod: { branch: main }
  staging: { branch: develop }
previews: { enabled: true, env_from: staging }
versions: { tags: "v*" }
```

Without `environments`, pushes deploy nothing.

## 2. Bind the project

You need the role `owner` on the project. If it has no code yet, create it first:

```sh
cactus project create shop                       # prints the project id
cactus bind acme/shop --project <project id>
```

A repository can be bound to one project only.

## 3. Store the webhook secret

An administrator of the platform writes it to OpenBao. There is no CLI command for this yet:

```sh
openssl rand -hex 32                              # the secret, also needed in step 4
bao kv put secret/<project id>/sync/webhook-secret value=<the secret>
```

`secret` is the mount, `CMAESTRO_OPENBAO_MOUNT`. For a private repository, and for commit statuses, also store a
GitHub token that can read contents and write commit statuses:

```sh
bao kv put secret/<project id>/sync/token value=<the GitHub token>
```

## 4. Add the webhook on GitHub

In the repository, **Settings → Webhooks → Add webhook**:

| Field | Value |
|---|---|
| Payload URL | `https://<cactus>/api/v1/hooks/github` |
| Content type | `application/json` |
| Secret | the one from step 3 |
| Events | **Pushes** and **Pull requests** |

## 5. Push

```sh
git push origin main
```

The commit gets a status named `cactus/prod`. Without a stored token there is no status; use `cactus status` instead.

## What is ignored

Draft pull requests, pull requests from forks, branches that no environment names, and tags that do not match. A pull
request from a fork is ignored on purpose: its code must not run with your variables. The log of the API gives the reason each time.

## When nothing happens

GitHub shows every delivery and its answer, under **Recent Deliveries**.

| Answer | Meaning |
|---|---|
| 202 `accepted` | the event was read; if nothing was built, the API's log says why |
| 200 `ignored` or `duplicate` | an event Cactus does not use, or one it had already |
| 401 | the repository is not bound, or the secret is missing or different |
| 503 | OpenBao cannot be reached |
