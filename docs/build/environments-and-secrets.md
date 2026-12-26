---
description: Give functions configuration and secrets, per environment.
---

# Environments and secrets

Variables are declared per environment in `cactus.yaml`, and functions read them as ordinary environment variables.

```yaml
environments:
  prod: { branch: main }
  staging: { branch: develop }
env:
  prod:
    LOG_LEVEL: warning
    API_KEY: { secret: true }
  staging:
    LOG_LEVEL: debug
    API_KEY: { secret: true }
```

| Written | Value comes from |
|---|---|
| `NAME: text` | the file |
| `NAME: { secret: true }` | the platform's secret store, and is hidden in logs |
| `NAME: { from: <connector>, name: X }` | a connector, see [below](#variables-of-a-github-repository) |

## Set a secret

```sh
cactus env set --env staging API_KEY             # reads standard input
pass show api-key | cactus env set API_KEY       # prod is the default
cactus env set TLS_KEY=@key.pem                  # from a file
cactus env list --env staging                    # names only
cactus env unset --env staging API_KEY
```

A value set this way only reaches a function when `cactus.yaml` declares its name.

## What happens to it

- The value is kept in OpenBao, at `<project id>/<environment>/<NAME>`. Cactus's database holds only the reference.
- **A deploy checks every reference.** If one is missing, the environment stays on its old release.
- It is read when an instance starts. It is never on a command line, and it is replaced by `***` in logs and errors.
- **After a change**, new instances have the new value within `env.refresh`, 30 seconds by default. Instances in use
  finish their calls first. No deploy is needed.

There is no command to read a value back.

## Tags and previews

A tag uses the variables of the main environment. A preview uses those of `previews.env_from`. Pull requests from forks are
never built, so their code cannot read your variables.

## Variables of a GitHub repository

A project that is [bound to a repository](../deploy/git.md) can read that repository's Actions **variables**:

```yaml
env_connectors:
  gh: { type: github }
env:
  prod:
    FEATURE_X: { from: gh, name: FEATURE_X }
```

GitHub never gives out Actions *secrets*, so keep those in Cactus.

## Stop serving an environment

```sh
cactus env retire --env staging             # add --secrets to delete its secrets as well
```
