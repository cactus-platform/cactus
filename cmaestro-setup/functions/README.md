# Function pods

With `CMAESTRO_SANDBOX=pod` the API runs function instances as pods in this namespace
instead of docker containers on its own host.

```sh
kubectl apply -f .
```

The API needs `kubectl` in its image and a service account bound by `rbac.yaml`
(namespace `cactus-system`, account `cmaestro-api`). Settings: `CMAESTRO_KUBECTL_BIN`,
`CMAESTRO_KUBE_CONTEXT` (outside a cluster) and `CMAESTRO_FUNCTIONS_NAMESPACE`.

- Pods run unprivileged (uid 65534, no capabilities, no service account token, seccomp
  RuntimeDefault), so the namespace can enforce the restricted Pod Security profile.
- Network `isolated` (the default, also used for `scoped` until its compiler exists) is
  the default-deny policy; `full` allows the internet but none of the cluster's own ranges.
  Enforcement needs a CNI that implements NetworkPolicy (Cilium, Calico).
- Environment values travel in a Secret created next to the pod over kubectl's standard
  input, never on a command line, and are deleted with the pod.
- Pods and secrets carry the label `cactus.dev/function=true`; a pod orphaned by a crashed
  API can be swept with `kubectl delete pod,secret -l cactus.dev/function=true -n cactus-functions`.
- Functions with `warm: N` keep N pods per environment running, whether they are called or not.
  The API stops them when it shuts down (SIGTERM) and starts them again when it comes back.
