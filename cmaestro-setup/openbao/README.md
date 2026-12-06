# OpenBao (platform secret store)

Default store for project secrets (`cactus env set`) and repository sync credentials.

```sh
kubectl apply -f .            # namespace, config, services, network policy, StatefulSet
./openbao-init.sh [context]   # once: init, unseal, KV v2, policy, API token
```

The script stores the API's access in the Secret `cactus-system/cmaestro-openbao`
(`CMAESTRO_OPENBAO_ADDR`, `_TOKEN`, `_MOUNT`); mount it with `envFrom` in the API deployment.
It prints the unseal key and root token once: keep them out of git.

After a restart OpenBao is sealed until someone unseals it (`bao operator unseal`). Use a cloud
KMS auto-unseal and several replicas (raft storage) before relying on it in production.
The listener is plain HTTP and only the `cactus-system` namespace may reach it.
