---
description: From a directory to a function that runs, and what to do when it does not.
---

# Everyday use

[All commands](commands.md) has every option.

## Deploy

```sh
cactus deploy --dry-run          # what would be sent, and what is left out
cactus deploy --name shop        # the first time: a new project
cactus deploy                    # then
cactus deploy --env dev          # to another environment of cactus.yaml
```

- Only files that changed are sent, and only [functions that use them](https://docs.cactus.bluepelicansoft.com/architecture/life-of-a-deploy) are built again.
  `--rebuild` builds all, for a newer base image or newer dependencies.
- `.env` files are left out, since they usually hold secrets. A `.cactusignore` file, written like `.gitignore`, names what else to
  leave out. Its line `!.env` sends that file anyway.
- An upload has 10 MiB at most.

## Variables and secrets

```sh
pass show db | cactus env set DB_PASSWORD       # from standard input: not in the history of your shell
cactus env set TLS_KEY=@key.pem --env staging   # from a file
cactus env import .env --env staging            # all of a file
cactus env diff staging prod                    # names that only one of them has
```

Values are never shown again. A function gets those that [`cactus.yaml` declares](https://docs.cactus.bluepelicansoft.com/build-functions/environments-and-secrets).

## Call

```sh
cactus invoke prod 'hello?name=ada'
cactus invoke prod orders --data @order.json    # POST; @- is standard input
cactus invoke prod orders --by-name             # whatever its routes are
```

The reply goes to standard output, and what is said about it to standard error.

## Go forward and back

```sh
cactus deployments                  # who deployed what, and how it went
cactus promote dev                  # what dev serves, in the next stage
cactus rollback                     # the last deployment with other code
cactus rollback 41 --env staging
```

Neither builds anything. A rollback brings back code, settings and the names of variables, not the values of secrets. See
[Releases, tags and previews](https://docs.cactus.bluepelicansoft.com/deploy/releases-and-aliases).

## Schedules, queues and workflows

```sh
cactus runs --state failed
cactus runs show <id>               # input, result, steps and attempts
cactus runs restart <id>            # again, with the same input
cactus runs start clean             # a scheduled function, now
cactus runs send <id> approval --data '{"ok": true}'   # a workflow waits for it
```

See [Schedules, queues and webhooks](https://docs.cactus.bluepelicansoft.com/build-functions/runs) and [Workflows](https://docs.cactus.bluepelicansoft.com/build-functions/workflows).

## Domains

```sh
cactus domain add api.shop.example --env prod   # prints a DNS record to add
cactus domain verify api.shop.example
cactus environment show prod                    # every address it has
```

See [Addresses](https://docs.cactus.bluepelicansoft.com/build-functions/addresses).

## Find out what is wrong

| Question | Command |
|---|---|
| Why did the deploy fail? | `cactus deployments show 48` |
| What does it print? | `cactus logs -f --function orders` |
| What does a call go through? | `cactus function show orders` |
| Which calls failed? | `cactus calls --outcome error --since 1h` |
| Where did the time go? | `cactus trace <invocation>` |
| What happened in this call? | `cactus invoke dev orders --debug` |
| May this user do that? | `cactus access check --user ada project.delete shop` |
| Is the platform itself fine? | `cactus stack`, for administrators |

`calls`, `trace`, `stats`, `usage` and `logs --since` need the [history](https://docs.cactus.bluepelicansoft.com/operate/observability) of the platform.
