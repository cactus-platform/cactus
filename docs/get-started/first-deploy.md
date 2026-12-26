---
description: Deploy a project, call it, read its logs, and give it a secret.
---

# Your first deploy

You have a [function](first-function.md), and the CLI is [connected](install-cli.md#connect).

## Deploy

In the directory of the project:

```sh
cactus deploy . --name my-project
```

```text
uploading . (408 bytes)
project 3bd2da98-302b-4544-bc14-5d78fffc14fb
status: building
status: ready
```

The project id is now in `.cactus-project`, so the next deploy is only `cactus deploy`. The first build of a
language takes longer, because its base image is downloaded.

## Call it

```sh
cactus invoke prod "hello?name=ada"      # in Go: "Hello?name=ada"
```

`prod` is the environment. A project without a `cactus.yaml` has only that one. Any HTTP client works too:

```sh
curl "$CACTUS_API/run/$(cat .cactus-project)/prod/hello?name=ada"
```

## Look at it

```sh
cactus list                      # environments, functions and routes
cactus logs --function hello     # what it printed; add -f to follow
cactus status                    # the state of the last build
```

## Configure it

Add a `cactus.yaml` next to the code:

```yaml
version: 1
environments:
  prod: { branch: main }
defaults:
  resources: { memory: 256Mi, timeout: 10s }
env:
  prod:
    GREETING: hello
    API_KEY: { secret: true }
```

Deploy again. This time it **fails**, because `API_KEY` has no value yet. The release that was serving keeps serving:

```text
status: failed
```

Set the secret and try again. Without a value on the command line, it is read from standard input, which keeps
it out of your shell history:

```sh
cactus env set API_KEY           # type the value, then Ctrl-D
cactus deploy
```

The function now reads both as ordinary environment variables.

## When a deploy fails

The CLI says that a build failed, not why. The reason is in the log of the API or, for a Git deploy, in the commit
status. [Troubleshooting](../operate/troubleshooting.md#a-deploy-fails) lists the usual causes.

## Next

- [cactus.yaml](../build/cactus-yaml.md), field by field
- [Deploy from Git](../deploy/git.md), with previews of pull requests
- [Demo projects](https://github.com/cactus-platform/cactus/tree/main/sandbox/demo) to copy from
