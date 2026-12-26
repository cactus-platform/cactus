---
description: Create a local k3d cluster with the whole platform in it.
---

# Kubernetes on your machine

One script creates a k3d cluster, builds the API image and installs the Helm chart. It only talks to its own cluster, never
to your current one.

## What you need

- Docker, `k3d`, `helm`, `kubectl` and `curl`
- [portless](https://portless.sh), with its proxy started: `portless proxy start`
- `GH_TOKEN`, a GitHub token that can read `cactus-platform/cmaestro-core`. The image build fetches that module with it

## Start

```sh
export GH_TOKEN=...
./deploy/quickstart.sh
```

It waits up to 15 minutes, since the first start pulls several images. Then:

```sh
export CACTUS_API=https://api.cactus-k8s.localhost
export CACTUS_TOKEN=$(cat .cactus-k8s/admin-token)
cactus project list
```

Functions now run as pods:

```sh
kubectl --context k3d-cactus -n cactus-functions get pods
```

## Options

| Variable | Default | About |
|---|---|---|
| `CACTUS_K3D_CLUSTER` | `cactus` | name of the cluster |
| `CACTUS_HTTP_PORT` | `8080` | port of the ingress on your machine |

## Remove it

```sh
./deploy/quickstart.sh down
```

This deletes the cluster and everything in it.
