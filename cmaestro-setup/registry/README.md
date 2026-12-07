# Image registry

`distribution` (registry:3) with its layers in SeaweedFS (bucket `cactus-registry`, created
by an init container). The pod is stateless, so it can be restarted or scaled freely.

```sh
registry/registry-secrets.sh   # copies the S3 credentials into this namespace
kubectl apply -f registry/
registry/push-base.sh          # the runtime base image function images are built from
```

## How the names work

Nodes cannot resolve cluster DNS names, so images are called `localhost:30500/...`:

- nodes pull through the `registry-nodeport` NodePort (a localhost registry is allowed over HTTP);
- the builder pod runs a `socat` sidecar that makes `localhost:30500` reach the registry
  service, so it pushes and builds `FROM` the same name;
- the registry serves blobs itself (`storage.redirect.disable`): by default it would redirect
  clients to a presigned URL on SeaweedFS' internal name, which neither can resolve.

Tested with throwaway containers (SeaweedFS with credentials, bucket creation twice, push, pull
back, restart); not on a cluster. NodePort access through `localhost` depends on kube-proxy
(iptables mode does it; check your CNI and proxy mode).

## Security

There is **no authentication** and the NodePort is open on every node: restrict port 30500 to the
cluster's nodes at your firewall. Anyone who can push there can replace a function image.
Add htpasswd or token auth plus `imagePullSecrets` before exposing it beyond a trusted network.
Deleted tags are not garbage-collected; run `registry garbage-collect` in a maintenance window.
