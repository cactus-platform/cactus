---
description: Install Cactus on a Kubernetes cluster with its Helm chart.
---

# Install with Helm

The chart installs the API and everything it needs: Postgres, two Redis, SeaweedFS, OpenBao, an image registry, a builder, and
the namespace where functions run.

## Before you start

- A cluster with a default storage class, and a network plugin that **enforces NetworkPolicy** (Cilium, Calico, k3s).
  Without one, functions are not isolated.
- Permission to run one **privileged** pod, the image builder. Read [the builder's risk](production.md#the-builder) first.
- One Cactus per cluster, unless you rename the two extra namespaces.

By default the volumes ask for about 140 GiB: 100 for SeaweedFS, 20 for Postgres and 20 for the builder.

## 1. Build the API image

No image is published, so build it from the root of the repository and push it where your nodes can pull it:

```sh
export GH_TOKEN=...      # reads cactus-platform/cmaestro-core
docker build -f cmaestro-api/Dockerfile --secret id=gh_token,env=GH_TOKEN \
  -t registry.example.com/cmaestro-api:1.0.0 .
docker push registry.example.com/cmaestro-api:1.0.0
```

## 2. Write your values

`my-values.yaml`:

```yaml
api:
  image:
    repository: registry.example.com/cmaestro-api
    tag: "1.0.0"

ingress:
  enabled: true
  className: nginx
  host: cactus.example.com
  tls: { enabled: true, secretName: cactus-tls }
```

## 3. Install

```sh
helm upgrade --install cactus deploy/helm/cactus \
  --namespace cactus --create-namespace \
  -f my-values.yaml --wait --timeout 15m
helm test cactus -n cactus
```

## 4. Connect

```sh
kubectl -n cactus get secret cactus-credentials -o jsonpath='{.data.admin-token}' | base64 -d
cactus login --api https://cactus.example.com
```

This token can do everything. Use it to [create users](../access.md#in-practice), then put it away.

Without an ingress, `kubectl -n cactus port-forward svc/cactus-api 8080:80` serves it on `http://localhost:8080`.

## Next

- [Production checklist](production.md)
- [Upgrades and backups](upgrades-and-backups.md)
- [The chart's reference](https://github.com/cactus-platform/cactus/blob/main/deploy/helm/cactus/README.md): your own Postgres or S3, every
  value, networks and RBAC
