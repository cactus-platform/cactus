---
description: Every command of cactus, by what you want to do.
---

# CLI

`cactus <command> --help` has every option. This page is for version 1.0. To install it, see [Install the CLI](../get-started/install-cli.md).

## Options of every command

| Option | About |
|---|---|
| `--api`, `--token` | the platform and the token. They win over `$CACTUS_API` and `$CACTUS_TOKEN` |
| `--profile` | which saved platform to use |

Commands about a project use the id in `.cactus-project`, or `--project`. Those that read take `--json`.

## Projects

| Command | About |
|---|---|
| `cactus deploy [dir] [--name shop]` | upload a directory and follow its build |
| `cactus status` | status of the last build |
| `cactus list` | environments and their functions |
| `cactus project list` | every project you may see |
| `cactus project create <name>` | a project without code |
| `cactus project edit <project> --name <new>` | rename |
| `cactus project delete <project>` | delete it with everything it has |
| `cactus bind <owner>/<repo>` | [deploy from Git](../deploy/git.md) |

## Variables

| Command | About |
|---|---|
| `cactus env list [--env prod]` | names, never values |
| `cactus env set NAME` | value from standard input, or `NAME=value`, or `NAME=@file` |
| `cactus env unset NAME` | remove |
| `cactus env retire [--secrets]` | stop serving the environment |

`--env` is `prod` by default.

## Call and watch

| Command | About |
|---|---|
| `cactus invoke <alias> <path>` | call a function |
| `cactus invoke prod orders --data @order.json` | with a body, as `POST` |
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
