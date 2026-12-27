---
description: Projects, deployments, functions and graphs on one screen, in the terminal.
---

# Terminal interface

```sh
cactus ui                        # asks where to go
cactus ui shop --env staging     # begins with a project
cactus ui --platform             # begins with the platform
```

It is part of the [CLI](cli.md), and uses the same platform and token. You see and may do what your [roles](../access.md) allow: an action
that you may not take is shown in parentheses, and says which right it needs.

```
 shop > prod
 last 15m                      ━ 10 calls a minute or more   ─ fewer   ! errors

 web ━━━┳━━> orders !.2% ━━━━━┳━━> stock !2%
        ┃                     │
        ┗━━━━━━━━━━━━━━━━━━━┓ ├──> another project
                            ┃ │
                            ┗━┻━━> users
```

## What it shows

| Of a project | |
|---|---|
| Dashboard | problems, stages, calls, times and the last output |
| Functions | what each does, and a form to call it |
| Stages | what each environment serves, how it differs from the stage before, and its variables |
| Deployments | who deployed what, and why one failed |
| Map | which function calls which, and where errors are |
| Metrics | graphs, past calls, their traces and X-rays |
| Logs | the output as it comes, with a filter |
| Settings | settings, the bound repository and the limit |

Opening a function shows what a call goes through, from the request to the response: access, cache, instance, `auth`, middlewares and the
handler. `t` lays a past call over it, so you see where it ended. `e` compares it with another stage.

Of the platform, it shows the projects, the services that Cactus runs on, people with their groups, roles and tokens, and the settings.

Calls, graphs, traces and the map need the [history](../observability.md#turning-it-on), and CPU and memory also need the setting
`telemetry.usage_every`.

## Keys

| Key | Does |
|---|---|
| arrows, or `h` `j` `k` `l` | move, and change tab |
| `1` to `9` | go to a tab |
| `enter`, `esc` | open, go back |
| `tab` | go to the next part of a page |
| `/` | filter a list |
| `:` | find any action by its name |
| `?` | the keys of this page |
| `O`, `E`, `P` | change project, environment or platform |
| `D` | deploy the directory you started it in |
| `r`, `q` | refresh, quit |

The bottom line shows the other keys of a page. The mouse works too: `--no-mouse` leaves it to the terminal, to select text.

## Changing something

A dialog says what will happen, and which command does the same. Promoting to `prod` or another restricted environment, rolling it back, retiring and deleting
ask you to type the name. The values of secrets are never shown, and a new token is shown once.

What you choose here does not change `cactus project use`. `U` does that.

## When it does not work

- It needs a terminal of 80 by 24 characters. Without one, for example in a pipeline, use the commands.
- `NO_COLOR=1` turns colours off.
- "The platform must be upgraded" means that the platform is older than the CLI. The other pages work.
- After an error, the last data stays, with its age in the corner, and it tries again less and less often.
