---
description: Build, test and release the command line and the SDK.
---

# Work on Saguaro

```sh
git clone https://github.com/cactus-platform/saguaro && cd saguaro
(cd sdk/go && go test ./...)
(cd cli && go test ./... && go build ./cmd/cactus)
```

| Folder | Holds |
|---|---|
| `sdk/go` | the client of the API, without dependencies |
| `sdk/go/profile` | the saved platforms |
| `cli/internal/command` | the commands |
| `cli/internal/tui` | the terminal interface |
| `cli/internal/flow` | the drawing of what a call goes through |

- The command line uses the SDK next to it, so one change can touch both.
- A new route of the API comes to Cactus first, then to the SDK, then to the command line.
- The screens are stored in `cli/internal/tui/testdata`. After changing one, run `go test ./internal/tui -update` and look at
  the difference.

## Releases

semantic-release publishes from `main`, from [conventional commits](https://www.conventionalcommits.org):

| Commit | Releases |
|---|---|
| `feat(sdk): …`, `fix(sdk): …` | the SDK, and the command line that contains it |
| `feat(cli): …`, `fix(cli): …` | the command line |
| others | nothing |

## These pages

They are in [`docs-saguaro`](https://github.com/cactus-platform/cactus/tree/main/docs-saguaro) of the cactus repository, which GitBook reads. After a release that changes commands,
`devtools/cli-docs.py <path of cactus>` writes [All commands](cli/commands.md) again.
