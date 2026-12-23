# Cactus API on Kubernetes

Order matters; everything is idempotent.

```sh
kubectl apply -f postgres/ -f redis/ -f store/ -f seaweedfs/ -f openbao/   # data services (see each folder)
registry/registry-secrets.sh && kubectl apply -f registry/       # image registry, stored in SeaweedFS
kubectl apply -f api/namespace.yaml -f functions/ -f builder/    # namespaces, RBAC, function pods, builder
openbao/openbao-init.sh                                          # once
api/api-secrets.sh                                               # once; prints the admin token
registry/push-base.sh                                            # once: the runtime base image
# build the API image (needs the private cmaestro-core module) and make it available to your nodes:
#   docker build -f cmaestro-api/Dockerfile --secret id=gh_token,env=GH_TOKEN -t <registry>/cmaestro-api:<tag> .
# then set that image in api/api-deployment.yaml
kubectl apply -f api/api-config.yaml -f api/api-deployment.yaml -f api/api-service.yaml
```

Then `cactus --api <url> --token <admin token> token create ...`.

The API refuses to start without `CMAESTRO_ADMIN_TOKEN` and `CMAESTRO_PASS_KEY` (both set by `api-secrets.sh`). The image
needs the private `cmaestro-core` module at build time: the token is mounted as a BuildKit
secret for one step and is not stored in any layer.

## Known limits

- One replica: live logs and the warm pool are in memory.
- The registry has no authentication; see `../registry/README.md`.
- No Ingress: expose the `cmaestro-api` service the way your cluster does. Function endpoints
  (`/run/...`) and the webhook are on the same service.
- Image builds use the docker-in-docker builder; see `../builder/README.md` for its risks.
