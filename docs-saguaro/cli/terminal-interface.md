---
description: Projects, deployments, functions and graphs on one screen, in the terminal.
---

# Terminal interface

```sh
cactus ui                        # asks where to go
cactus ui shop --env staging     # begins with a project
cactus ui --platform             # begins with the platform
```

It shows functions and what a call goes through, stages, deployments, the map of who calls whom, graphs, traces, logs, access and
settings. It uses the same platform, token and rights as the commands.

| Key | Does |
|---|---|
| `?` | the keys of this page |
| `:` | find any action by its name |
| `/` | filter a list |
| `O`, `E`, `P` | change project, environment or platform |
| `D` | deploy the directory you started it in |
| `q` | quit |

A dialog that changes something shows the command that does the same, which is a good way to learn them. Promoting to `prod`, rolling it back,
retiring and deleting ask for the name first.

It needs 80 by 24 characters. `--no-mouse` leaves the mouse to the terminal, to select text.

The [reference](https://docs.cactus.bluepelicansoft.com/reference/terminal-interface) describes every page and key.
