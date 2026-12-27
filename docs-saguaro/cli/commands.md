---
description: Every command of cactus with its options, from its own help.
---

# All commands

`cactus <command> --help` says the same for the version that you have. Every command also takes
[`--api`, `--token` and `--profile`](platforms.md#what-comes-first).

## Projects

### cactus bind

Bind the project to a Git repository, so pushes deploy it

```sh
cactus bind <owner>/<repo>
```

| Option | About |
|---|---|
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--provider <string>` | git provider (default "github") |

### cactus deploy

Upload a directory and follow its build.

Files such as .env are left out, since they usually hold secrets: set them with
"cactus env set" instead. Name other files to leave out in .cactusignore, which is
written like .gitignore; the line !.env sends that file anyway.

Only files that changed are sent, and only functions that use them are built. With
--rebuild all are, to get a newer base image or newer versions of dependencies.

```sh
cactus deploy [dir]
```

For example:

```sh
cactus deploy
cactus deploy --env dev
cactus deploy ./shop --name shop
cactus deploy --dry-run
```

| Option | About |
|---|---|
| `--dry-run` | only list the files that would be sent, and those left out |
| `--env <string>` | an environment that cactus.yaml declares (default: the main one) |
| `--name <string>` | name of a new project (default: the directory name) |
| `--project <string>` | id or name of the project (default: the one of the directory, else a new one) |
| `--rebuild` | build every function again, also those that did not change |
| `--wait` | wait for the build to finish (default true) |

### cactus deployments

List who deployed what and how it went, newest first

```sh
cactus deployments
```

For example:

```sh
cactus deployments --env prod
cactus deployments show 48
```

| Option | About |
|---|---|
| `--env <string>` | only of this environment, tag or preview |
| `--json` | print JSON |
| `-n, --limit <int>` | how many to show at most (default 20) |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus deployments show

Show one, and why it failed with the end of its output

```sh
cactus deployments show <number or id>
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus domain

Manage the domains where functions answer. A domain leads to one environment of a project, once a record in its DNS shows that it is yours.

```sh
cactus domain
```

| Option | About |
|---|---|
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus domain add

Let a domain lead to an environment, or to another one

```sh
cactus domain add <domain>
```

| Option | About |
|---|---|
| `--env <string>` | the environment (default: prod) |
| `--json` | print JSON |
| `--trust` | skip the DNS record; only for administrators |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus domain list

List the domains of the project

```sh
cactus domain list
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus domain remove

Take a domain from the project

```sh
cactus domain remove <domain>
```

| Option | About |
|---|---|
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus domain verify

Check the DNS record of a domain, and open the domain

```sh
cactus domain verify <domain>
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus env

Manage the variables and secrets of an environment

```sh
cactus env
```

| Option | About |
|---|---|
| `--env <string>` | environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus env diff

Compare the variable names of two environments, never the values

```sh
cactus env diff <environment> <environment>
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--env <string>` | environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus env import

Set every variable of a file such as .env, after asking.

The file has lines such as NAME=value. Comments, "export" and quotes are understood,
and a value in quotes can span lines. Other variables in a value are not replaced.

```sh
cactus env import <file>
```

For example:

```sh
cactus env import .env --env staging
```

| Option | About |
|---|---|
| `--yes` | do not ask |
| `--env <string>` | environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus env list

List the names of the variables; values are never shown

```sh
cactus env list
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--env <string>` | environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus env retire

Stop serving an environment

```sh
cactus env retire
```

| Option | About |
|---|---|
| `--secrets` | also delete the secrets of the environment |
| `--env <string>` | environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus env set

Set a variable; without a value, it is read from stdin

```sh
cactus env set NAME[=value|=@file]
```

For example:

```sh
cactus env set GREETING=hello
cactus env set --env staging TLS_KEY=@key.pem
pass show db | cactus env set DB_PASSWORD
```

| Option | About |
|---|---|
| `--env <string>` | environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus env unset

Remove a variable

```sh
cactus env unset NAME
```

| Option | About |
|---|---|
| `--env <string>` | environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus environment

Manage environments, tags and previews. To manage the variables of an environment, use cactus env.

```sh
cactus environment
```

| Option | About |
|---|---|
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus environment list

List what the project serves

```sh
cactus environment list
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus environment retire

Stop serving an environment

```sh
cactus environment retire <name>
```

| Option | About |
|---|---|
| `--secrets` | also delete the secrets of the environment |
| `--yes` | do not ask for confirmation |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus environment show

Show the functions and the variable names of an environment

```sh
cactus environment show <name>
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus function

Look at functions, and at what a call of one goes through

#### cactus function list

List the functions of an environment

```sh
cactus function list
```

| Option | About |
|---|---|
| `--env <string>` | the environment, tag or preview (default "prod") |
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus function show

Show what a call goes through, from the request to the response

```sh
cactus function show <name>
```

For example:

```sh
cactus function show orders --env staging
```

| Option | About |
|---|---|
| `--env <string>` | the environment, tag or preview (default "prod") |
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus invoke

Call a function. The reply goes to stdout, and what is said about it to stderr.

The alias is an environment such as prod, a tag, or preview/&lt;owner&gt;/&lt;name&gt;/&lt;pr&gt;.

```sh
cactus invoke <alias> [path]
```

For example:

```sh
cactus invoke prod 'hello?name=ada'
cactus invoke prod orders --data '{"item": 1}'
cactus invoke dev orders --data @order.json --debug
cactus invoke dev AdminController::set_admin
```

| Option | About |
|---|---|
| `--by-name` | the path is the name of a function, called whatever its routes are |
| `--data <string>` | JSON payload, or @file, or @- for stdin |
| `--debug` | show everything about the call (the environment must not be restricted, and telemetry.debug_keep must be set) |
| `--method <string>` | HTTP method (default: POST with --data, otherwise GET) |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus list

Show the environments of the project and their functions

```sh
cactus list
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus overview

Show the platform, or one project, on one page

```sh
cactus overview [project]
```

| Option | About |
|---|---|
| `--json` | print JSON |

### cactus project

Manage projects

#### cactus project create

Create a project without code

```sh
cactus project create <name>
```

#### cactus project delete

Delete a project with everything it has

```sh
cactus project delete <id or name>
```

| Option | About |
|---|---|
| `--force` | delete even while a build is running |
| `--yes` | do not ask for confirmation |

#### cactus project edit

Rename a project

```sh
cactus project edit <id or name>
```

For example:

```sh
cactus project edit shop --name store
```

| Option | About |
|---|---|
| `--name <string>` | the new name (required) |

#### cactus project list

List projects

```sh
cactus project list
```

| Option | About |
|---|---|
| `--json` | print JSON |

#### cactus project use

Remember the project to work on, for this platform. Without arguments, show it.

Commands then use it when there is no --project and the directory has no project of
its own. The environment is that of commands with --env. These never use the
selection: deploy, env retire, settings, limit and project delete.

```sh
cactus project use [id or name]
```

For example:

```sh
cactus project use shop --env staging
cactus project use --clear
```

| Option | About |
|---|---|
| `--clear` | forget the project |
| `--env <string>` | also remember this environment |
| `--json` | print JSON |

### cactus promote

Serve in the next stage what this one serves, without building.

The order comes from "stages" in cactus.yaml, as of the last deployment to the main
environment. The next stage gets the same code, with variables of its own.

```sh
cactus promote <stage>
```

For example:

```sh
cactus promote staging
```

| Option | About |
|---|---|
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--yes` | do not ask for confirmation |

### cactus rollback

Serve an earlier deployment of an environment again, without building.

Without a deployment, go back to the last one with other code. The code, the settings
of cactus.yaml and the names of the variables come back. The values of secrets do
not. A rollback is a deployment too: a second one brings back what you left.

```sh
cactus rollback [number or id]
```

For example:

```sh
cactus rollback
cactus rollback 41 --env staging
```

| Option | About |
|---|---|
| `--env <string>` | the environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--yes` | do not ask for confirmation |

### cactus status

Show the build status of the project, and the Git state of the directory.

The Git state is shown in a terminal and with --json. It does not use the network
unless --fetch is given, which runs git fetch and changes no files.

```sh
cactus status
```

| Option | About |
|---|---|
| `--fetch` | run git fetch first, to know what others pushed |
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus ui

Open the terminal interface: projects, functions, stages, deployments, logs,
graphs, access and settings, on one screen.

It asks where to go, unless you name a project. Press ? for the keys and : for any
action by its name. What you choose there does not change "cactus project use".

```sh
cactus ui [id or name]
```

For example:

```sh
cactus ui
cactus ui shop --env staging
cactus ui --platform
```

| Option | About |
|---|---|
| `--env <string>` | the environment to begin with |
| `--no-mouse` | leave the mouse to the terminal, to select text |
| `--platform` | begin with the platform |

### cactus unbind

Remove the Git binding, so pushes no longer deploy the project

```sh
cactus unbind
```

| Option | About |
|---|---|
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--yes` | do not ask for confirmation |

## Watching

### cactus calls

List past calls, newest first

```sh
cactus calls
```

For example:

```sh
cactus calls --env prod --outcome error --since 1h
```

| Option | About |
|---|---|
| `--env <string>` | only this environment |
| `--function <string>` | only this function |
| `--json` | print JSON |
| `-n, --limit <int>` | how many to show at most (default 20) |
| `--outcome <string>` | only these: error, refused, slow or cold |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--since <string>` | a time such as 2026-01-31T10:00:00Z, or how long ago such as 2h |
| `--until <string>` | like --since |

### cactus logs

Show function logs

```sh
cactus logs
```

For example:

```sh
cactus logs -f
cactus logs --env prod --function hello --since 2h --level error
```

| Option | About |
|---|---|
| `--env <string>` | only this environment |
| `-f, --follow` | keep streaming new lines |
| `--function <string>` | only this function |
| `--grep <string>` | only lines containing this text |
| `--invocation <string>` | only this invocation |
| `--json` | print one JSON object per line |
| `--level <string>` | only this level, such as error, for lines that are JSON |
| `-n, --lines <int>` | how many past lines to show first (default 50) |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--since <string>` | a time, or how long ago such as 2h: also reads the lines that were kept |
| `--until <string>` | like --since |

### cactus runs

List what schedules, queues and workflows run, newest first

```sh
cactus runs
```

For example:

```sh
cactus runs --state failed
cactus runs show 0198c5a0-7f1e-7000-8000-000000000001
cactus runs start clean --env staging
```

| Option | About |
|---|---|
| `--before <string>` | only older ones than the run with this id |
| `--env <string>` | only of this environment |
| `--function <string>` | only of this function |
| `--json` | print JSON |
| `-n, --limit <int>` | how many to show at most (default 20) |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--state <string>` | only those that are waiting, running, succeeded, failed, canceled |

#### cactus runs cancel

Cancel one that is not over

```sh
cactus runs cancel <id>
```

| Option | About |
|---|---|
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus runs restart

Begin one that is over again, with the same input

```sh
cactus runs restart <id>
```

| Option | About |
|---|---|
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus runs send

Send an event to a workflow, which waits for it or will

```sh
cactus runs send <id> <event>
```

For example:

```sh
cactus runs send 0198c5a0-7f1e-7000-8000-000000000001 approval --data '{"by": "ada"}'
```

| Option | About |
|---|---|
| `--data <string>` | what the step that waits gets: JSON, or @file, or @- for stdin |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus runs show

Show one with its input, result, steps and attempts

```sh
cactus runs show <id>
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

#### cactus runs start

Run a function without waiting for it, and print the id of the run

```sh
cactus runs start <function>
```

For example:

```sh
cactus runs start clean
cactus runs start mail.send --data '{"to": "ada"}' --delay 10m
```

| Option | About |
|---|---|
| `--data <string>` | its input: a JSON object, or @file, or @- for stdin |
| `--delay <duration>` | wait this long first, such as 10m |
| `--env <string>` | the environment (default "prod") |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |

### cactus stats

Sum up the calls of each function, over the last hour by default

```sh
cactus stats
```

For example:

```sh
cactus stats --since 24h
cactus stats --function hello --step 5m
```

| Option | About |
|---|---|
| `--env <string>` | only this environment |
| `--function <string>` | only this function |
| `--json` | print JSON |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--since <string>` | a time such as 2026-01-31T10:00:00Z, or how long ago such as 2h |
| `--step <string>` | one row for each of these times, in whole minutes such as 5m |
| `--until <string>` | like --since |

### cactus trace

Show the steps of a call, and of the calls it made

```sh
cactus trace <trace or invocation id>
```

| Option | About |
|---|---|
| `--json` | print JSON |

### cactus usage

Show the CPU and memory of instances, newest first

```sh
cactus usage
```

| Option | About |
|---|---|
| `--env <string>` | only this environment |
| `--function <string>` | only this function |
| `--json` | print JSON |
| `-n, --limit <int>` | how many to show at most (default 20) |
| `--project <string>` | id or name of the project (default: the one of the directory, else of cactus project use) |
| `--since <string>` | a time such as 2026-01-31T10:00:00Z, or how long ago such as 2h |
| `--until <string>` | like --since |

## You and your platforms

### cactus login

Remember a platform and your token for it, and use it from now on.

It is kept as a profile, named with --profile or after the host. Tokens are kept
as plain text in ~/.config/cactus/config.json, which only you can read.

```sh
cactus login
```

For example:

```sh
cactus login --api https://api.example.com
cactus login --profile local --api http://localhost:8080
cactus login --with-token < token.txt
```

| Option | About |
|---|---|
| `--with-token` | read the token from stdin |

### cactus logout

Forget your token for the current platform, or the one of --profile. The token itself stays valid: end it with cactus me revoke.

```sh
cactus logout
```

### cactus me

Show who you are, or manage your personal tokens

```sh
cactus me
```

| Option | About |
|---|---|
| `--json` | print JSON |

#### cactus me revoke

Revoke a personal token

```sh
cactus me revoke <token-id>
```

#### cactus me token

Create a personal token; its secret goes to stdout

```sh
cactus me token
```

| Option | About |
|---|---|
| `--expires-in <string>` | lifetime, e.g. 720h (default: never) |
| `--name <string>` | what the token is for (default "token") |

#### cactus me tokens

List personal tokens

```sh
cactus me tokens
```

| Option | About |
|---|---|
| `--json` | print JSON |

### cactus profile

Choose between platforms

#### cactus profile delete

Forget a platform and your token for it

```sh
cactus profile delete <name>
```

#### cactus profile list

List the platforms you logged in to

```sh
cactus profile list
```

| Option | About |
|---|---|
| `--json` | print JSON |

#### cactus profile use

Use this platform from now on

```sh
cactus profile use <name>
```

## Versions of cactus

### cactus uninstall

Remove an installed version

```sh
cactus uninstall <version>
```

### cactus update

Install the latest version, or another one, and use it

```sh
cactus update [version | graft]
```

| Option | About |
|---|---|
| `--from-api` | install what the platform recommends, for this platform |

### cactus use

Use an installed version from now on

```sh
cactus use <version>
```

### cactus version

Show the version of this program, and of what it works with

```sh
cactus version
```

| Option | About |
|---|---|
| `--json` | print JSON |

### cactus versions

List the installed versions, and what uses them

```sh
cactus versions
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--remote` | list all released versions |

## Administration

### cactus access

Check rights

#### cactus access check

Tell whether something is allowed, and why

```sh
cactus access check <action> [project-or-function]
```

For example:

```sh
cactus access check --user ada project.delete shop
```

| Option | About |
|---|---|
| `--as <string>` | the function that asks, as project/environment/function |
| `--json` | print JSON |
| `--user <string>` | the user who asks |

### cactus group

Manage groups

#### cactus group add

Add a user to a group

```sh
cactus group add <group> <user>
```

#### cactus group create

Create a group

```sh
cactus group create <name>
```

#### cactus group delete

Delete a group

```sh
cactus group delete <name>
```

#### cactus group list

List groups and their members

```sh
cactus group list
```

| Option | About |
|---|---|
| `--json` | print JSON |

#### cactus group remove

Remove a user from a group

```sh
cactus group remove <group> <user>
```

### cactus limit

Limit what the functions of a project may do at most

#### cactus limit reset

Go back to the default limit

```sh
cactus limit reset <project>
```

#### cactus limit set

Replace the limit; without actions, functions may do nothing

```sh
cactus limit set <project> [action@pattern]...
```

#### cactus limit show

Show the limit of a project

```sh
cactus limit show <project>
```

| Option | About |
|---|---|
| `--json` | print JSON |

### cactus role

Give and take roles

#### cactus role give

Give a role to a user or a group

```sh
cactus role give <role> [project-or-pattern]
```

For example:

```sh
cactus role give --user ada viewer shop
```

| Option | About |
|---|---|
| `--group <string>` | the group that gets the role |
| `--user <string>` | the user who gets the role |

#### cactus role list

List who has which role

```sh
cactus role list
```

| Option | About |
|---|---|
| `--json` | print JSON |

#### cactus role remove

Take a role back

```sh
cactus role remove <id>
```

### cactus settings

Change timeouts, sizes and other numbers

```sh
cactus settings
```

| Option | About |
|---|---|
| `--project <string>` | name or id of a project (default: the whole platform) |

#### cactus settings list

List the settings and their values

```sh
cactus settings list
```

| Option | About |
|---|---|
| `--json` | print JSON |
| `--project <string>` | name or id of a project (default: the whole platform) |

#### cactus settings reset

Go back to the default

```sh
cactus settings reset <key>
```

| Option | About |
|---|---|
| `--max` | the most that projects may ask for in cactus.yaml |
| `--project <string>` | name or id of a project (default: the whole platform) |

#### cactus settings set

Change a setting

```sh
cactus settings set <key> <value>
```

For example:

```sh
cactus settings set telemetry.debug_keep 5m --project shop
```

| Option | About |
|---|---|
| `--max` | the most that projects may ask for in cactus.yaml |
| `--project <string>` | name or id of a project (default: the whole platform) |

### cactus stack

Show whether the services that Cactus runs on work

```sh
cactus stack
```

| Option | About |
|---|---|
| `--json` | print JSON |

### cactus token

Manage API tokens for programs (needs an admin token)

#### cactus token create

Create a token; its secret goes to stdout

```sh
cactus token create
```

For example:

```sh
cactus token create --name ci --scopes deploy,logs --expires-in 720h
```

| Option | About |
|---|---|
| `--expires-in <string>` | lifetime, e.g. 720h (default: never) |
| `--name <string>` | what the token is for (required) |
| `--project <string>` | restrict the token to one project, by id or name |
| `--scopes <string>` | comma separated: admin, deploy, logs, invoke (default "deploy") |

#### cactus token list

List tokens, without their secrets

```sh
cactus token list
```

| Option | About |
|---|---|
| `--json` | print JSON |

#### cactus token revoke

Revoke a token

```sh
cactus token revoke <id>
```

### cactus user

Manage people and their tokens

#### cactus user create

Create a user

```sh
cactus user create <name>
```

| Option | About |
|---|---|
| `--email <string>` | email address, for your own records |

#### cactus user disable

Refuse a user at once

```sh
cactus user disable <name>
```

#### cactus user enable

Let a disabled user in again

```sh
cactus user enable <name>
```

#### cactus user list

List users

```sh
cactus user list
```

| Option | About |
|---|---|
| `--json` | print JSON |

#### cactus user revoke

Revoke a personal token

```sh
cactus user revoke <user> <token-id>
```

#### cactus user token

Create a personal token; its secret goes to stdout

```sh
cactus user token <user>
```

| Option | About |
|---|---|
| `--expires-in <string>` | lifetime, e.g. 720h (default: never) |
| `--name <string>` | what the token is for (default "token") |

#### cactus user tokens

List personal tokens

```sh
cactus user tokens <user>
```

| Option | About |
|---|---|
| `--json` | print JSON |
