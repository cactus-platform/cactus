# Cactus API on Kubernetes

Order matters; everything is idempotent.

```sh
kubectl apply -f postgres/ -f redis/ -f seaweedfs/ -f openbao/   # data services (see each folder)
kubectl apply -f api/namespace.yaml -f functions/ -f builder/    # namespaces, RBAC, function pods, builder
openbao/openbao-init.sh                                          # once
api/api-secrets.sh                                               # once; prints the admin token
# set CMAESTRO_REGISTRY_ENDPOINT in api/api-config.yaml, build and push the image:
#   docker build -f cmaestro-api/Dockerfile --secret id=gh_token,env=GH_TOKEN -t <registry>/cmaestro-api:<tag> .
kubectl apply -f api/api-config.yaml -f api/api-deployment.yaml -f api/api-service.yaml
```

Then `cactus --api <url> --token <admin token> token create ...`.

The API refuses to start without `CMAESTRO_ADMIN_TOKEN` (set by `api-secrets.sh`). The image
needs the private `cmaestro-core` module at build time: the token is mounted as a BuildKit
secret for one step and is not stored in any layer.

## Known limits

- One replica: live logs and the warm pool are in memory.
- A registry reachable both by the builder (push) and by the nodes (pull) is not part of
  these manifests yet; `CMAESTRO_REGISTRY_ENDPOINT` must point at one.
- No Ingress: expose the `cmaestro-api` service the way your cluster does. Function endpoints
  (`/run/...`) and the webhook are on the same service.
- Image builds use the docker-in-docker builder; see `../builder/README.md` for its risks.
