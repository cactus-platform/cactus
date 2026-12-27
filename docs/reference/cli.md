---
description: Every command of cactus, by what you want to do.
---

# CLI

`cactus <command> --help` has every option. This page is for the latest version: `cactus version` shows yours, and `cactus update` gets it.
To install it, see [Install the CLI](../get-started/install-cli.md). [Saguaro](https://docs.cactus.bluepelicansoft.com/saguaro) has guides, and every command with its options. For all of it on one screen, see [Terminal interface](terminal-interface.md).

## Options of every command

| Option | About |
|---|---|
| `--api`, `--token` | the platform and the token. They win over `$CACTUS_API` and `$CACTUS_TOKEN` |
| `--profile` | which saved platform to use |

Commands that read take `--json`.

## Which project

A command about a project works on the first of these:

1. `--project`, a name or an id
2. the id in the `.cactus-project` file of the directory, which the first deploy writes
3. the project of `cactus project use`, kept per platform. The command says so when it uses it

| Command | About |
|---|---|
| `cactus project use shop [--env staging]` | choose the project, and maybe the environment, for every directory |
| `cactus project use` | show it. `--clear` forgets it |
| `cactus overview` | the platform on one page |
| `cactus overview shop` | one project: deployments, environments, traffic, settings |

`deploy`, `env retire`, `settings`, `limit` and `project delete` never use the third.

## Projects

| Command | About |
|---|---|
| `cactus deploy [dir] [--name shop]` | upload a directory and follow its build |
| `cactus deploy --env dev` | to another environment that `cactus.yaml` declares |
| `cactus deploy --rebuild` | build every function again, for a newer base image or newer dependencies |
| `cactus deploy --dry-run` | list what would be sent, and send nothing |
| `cactus status [--fetch]` | the last build, what is live, and the Git state of the directory |
| `cactus list` | environments and their functions |
| `cactus project list` | every project you may see |
| `cactus project create <name>` | a project without code |
| `cactus project edit <project> --name <new>` | rename |
| `cactus project delete <project>` | delete it with everything it has |
| `cactus bind <owner>/<repo>` | [deploy from Git](../deploy/git.md) |
| `cactus unbind` | pushes no longer deploy the project. What it serves stays |

`deploy` leaves out `.env` files, which usually hold secrets. A `.cactusignore` file, written like `.gitignore`, names what else to leave
out, and its line `!.env` sends that file anyway.

## Deployments and environments

| Command | About |
|---|---|
| `cactus deployments [--env prod]` | who deployed what, and how it went |
| `cactus deployments show 48` | one of them: why it failed, and the end of its output |
| `cactus runs [--env prod] [--state failed]` | what schedules, queues and workflows [run](../runs.md) |
| `cactus runs show <id>` | its input, result, steps and attempts |
| `cactus runs start <function>`, `restart <id>`, `cancel <id>` | run a function without waiting, begin again, stop |
| `cactus runs send <id> <event> [--data ...]` | end a wait of a [workflow](../workflows.md#events) |
| `cactus rollback [48] [--env prod]` | [serve an earlier one again](../deploy/releases-and-aliases.md#go-back), without building |
| `cactus promote staging` | [serve in the next stage](../deploy/releases-and-aliases.md#promote) what this one serves |
| `cactus environment list`, `show`, `retire` | environments, tags and previews |
| `cactus domain list`, `add <domain> [--env name]`, `verify`, `remove` | the [domains](../build/addresses.md) of the project |
| `cactus function list` | functions of an environment |
| `cactus function show orders` | what a call goes through: access, cache, instance, `auth`, middlewares, handler |

## Variables

| Command | About |
|---|---|
| `cactus env list [--env prod]` | names, never values |
| `cactus env set NAME` | value from standard input, or `NAME=value`, or `NAME=@file` |
| `cactus env unset NAME` | remove |
| `cactus env import .env` | set those of a file |
| `cactus env diff staging prod` | names that only one of them has |
| `cactus env retire [--secrets]` | stop serving the environment |

`--env` is `prod` by default.

## Call and watch

| Command | About |
|---|---|
| `cactus invoke <alias> <path>` | call a function |
| `cactus invoke prod orders --data @order.json` | with a body, as `POST` |
| `cactus invoke prod orders --by-name` | whatever its routes are |
| `cactus invoke dev hello --debug` | with [every step](../observability.md#debug-calls-and-x-rays) |
| `cactus logs -f` | follow the output |
| `cactus logs --function hello --since 2h --level error` | past output |
| `cactus calls --outcome error --since 1h` | past calls: `error`, `refused`, `slow` or `cold` |
| `cactus trace <invocation>` | the steps of a call, and of the calls it made |
| `cactus stats --since 24h` | calls, errors and times per function |
| `cactus usage` | CPU and memory of instances |

`calls`, `trace`, `stats`, `usage` and `logs --since` need the [history](../observability.md#turning-it-on).

## You

| Command | About |
|---|---|
| `cactus login --api <url>` | save a platform and your token |
| `cactus logout` | forget the token here. It stays valid |
| `cactus profile list`, `use`, `delete` | saved platforms |
| `cactus me` | who you are, and your rights |
| `cactus me token --name laptop` | a new personal token |
| `cactus me tokens`, `cactus me revoke <id>` | list them, end one |

## Administration

| Command | About |
|---|---|
| `cactus stack` | whether the services that Cactus runs on work |
| `cactus user create`, `list`, `disable`, `enable` | people |
| `cactus user token <user>`, `tokens`, `revoke` | their tokens |
| `cactus group create`, `list`, `delete`, `add`, `remove` | groups |
| `cactus role give <role> [project] --user <user>` | or `--group` |
| `cactus role list`, `cactus role remove <id>` | |
| `cactus limit show`, `set`, `reset` | the most that functions of a project may do |
| `cactus access check <action> [project]` | whether it is allowed, and why |
| `cactus settings list`, `set`, `reset` | [settings](../settings.md) |
| `cactus token create --name ci --scopes deploy,logs` | a token for a program |
| `cactus token list`, `cactus token revoke <id>` | |

## In scripts

Results go to standard output, and remarks to standard error. Without a terminal, tables have no header and no colour. The exit code is 0, 1 when a command
fails, and 2 when it is used wrongly.

```sh
export CACTUS_API=https://cactus.example.com CACTUS_TOKEN=...
cactus deploy . --project "$PROJECT_ID"      # exit code 1 if the build fails
```
