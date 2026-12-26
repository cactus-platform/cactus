---
description: Start the whole platform on your machine with one command.
---

# Run Cactus locally

One script starts everything on Docker. It touches no cluster and reads no `.env` file.

## What you need

- Docker, running, with Compose
- Go 1.26.3 or later, Python 3, Node.js 24, `curl` and `openssl`
- [portless](https://portless.sh), which gives local services names instead of ports

## Start it

```sh
git clone https://github.com/cactus-platform/cactus && cd cactus
portless proxy start      # once
./run.sh
```

The first start downloads images, so it takes a few minutes. Then the API answers:

```sh
curl https://api.cactus.localhost/healthz
```

{% hint style="info" %}
Use an ordinary clone, not a `git worktree`. Portless gives worktrees other names, and the script then
stops with "openbao did not become ready".
{% endhint %}

## Use it

In another terminal, at the root of the repository:

```sh
devtools/cli.sh                       # downloads the CLI to bin/cactus
export PATH="$PWD/bin:$PATH"
export CACTUS_API=https://api.cactus.localhost
export CACTUS_TOKEN=$(cat .cactus-dev/admin-token)
cactus project list
```

The API describes itself at <https://api.cactus.localhost/docs>. Paste the token in **Authorize** to try calls.

## What runs

| Service | Role | Address |
|---|---|---|
| API | the platform | `https://api.cactus.localhost` |
| Postgres | projects, releases, users | `127.0.0.1:25432` |
| Redis | build status, webhook deliveries | `127.0.0.1:26379` |
| Store (a second Redis) | cached replies, sessions, settings | `127.0.0.1:26380` |
| SeaweedFS | source archives (S3) | `https://seaweedfs.cactus.localhost` |
| OpenBao | secrets | `https://openbao.cactus.localhost` |
| Registry | function images | `localhost:5001` |
| ClickHouse, optional | past calls, traces and logs | `https://clickhouse.cactus.localhost` |

Functions run as containers on your Docker.

## Other commands

```sh
./run.sh --history   # also start ClickHouse, to keep past calls
./run.sh down        # stop the services, keep their data
./run.sh reset       # stop them and DELETE their data
```

{% hint style="warning" %}
The local OpenBao keeps secrets in memory. Set them again with `cactus env set` after it restarts.
{% endhint %}

To try Kubernetes on your machine instead, see the [k3d quickstart](../deploy/kubernetes-quickstart.md).
