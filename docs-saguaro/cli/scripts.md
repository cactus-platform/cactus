---
description: Exit codes, JSON, tokens for programs, and an example for GitHub Actions.
---

# Scripts and CI

- **Exit codes:** 0, 1 when a command fails, 2 when it is used wrongly. `cactus deploy` waits for the build, so a failed build is a 1.
- **Output:** results go to standard output, remarks to standard error. Without a terminal, tables have no header and no colour.
- **JSON:** commands that read take `--json`. `cactus logs --json` prints one object per line.
- **Questions:** commands that ask for confirmation take `--yes`.

```sh
cactus runs --state failed --json | jq -r '.[].id' | while read -r id; do
  cactus runs restart "$id"
done
```

## A token for a program

A script should not have your rights. An administrator creates a token that can do less:

```sh
cactus token create --name ci --scopes deploy,logs
```

The secret goes to standard output, and is shown only once. Give it to the job as `CACTUS_TOKEN`. Nothing is written to disk
when the address and the token come from variables.

## GitHub Actions

```yaml
name: Deploy
on:
  push:
    branches: [main]
jobs:
  deploy:
    runs-on: ubuntu-latest
    env:
      CACTUS_API: https://cactus.example.com
      CACTUS_TOKEN: ${{ secrets.CACTUS_TOKEN }}
    steps:
      - uses: actions/checkout@v4
      - run: |
          curl -fsSL https://raw.githubusercontent.com/cactus-platform/graft/main/install.sh | sh
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"
      - run: cactus deploy --project "${{ vars.CACTUS_PROJECT }}"
```

`CACTUS_PROJECT` is the id of the project. Without `--project`, a checkout without a `.cactus-project` file would become a new one.

The platform can also deploy by itself when you push: see [Deploy from Git](https://docs.cactus.bluepelicansoft.com/deploy/git).
