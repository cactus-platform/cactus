# Cactus on Kubernetes: technical reference

How the `cactus` chart is put together, what talks to what, and how to debug it.
An interactive version of the first two diagrams is in [`architecture.html`](https://github.com/cactus-platform/cactus/blob/main/deploy/helm/cactus/architecture.html).

Everything below comes from the chart's templates and from `cmaestro-setup/`. What the API itself does on a
deploy or a call is in the [architecture pages](https://github.com/cactus-platform/cactus/blob/main/docs/architecture/overview.md) of the documentation.

## 1. Components

```mermaid
flowchart LR
  client["CLI / browser"] -->|HTTPS| ing["Ingress (optional)"]
  gh["GitHub"] -->|webhook| ing
  ing --> api

  subgraph rel["release namespace"]
    api["cmaestro-api<br/>1 replica"]
    pg[("Postgres")]
    rd[("Redis")]
    st[("Store (Redis):<br/>cached replies, sessions, settings")]
    bao[("OpenBao")]
    s3[("SeaweedFS S3")]
    reg["registry<br/>NodePort 30500"]
    api -->|sql| pg
    api -->|keyval| rd
    api -->|"cache, sessions, settings"| st
    api -->|secrets| bao
    api -->|S3| s3
    reg -->|layers| s3
  end

  subgraph build["cactus-build"]
    bld["builder<br/>docker-in-docker, PRIVILEGED"]
  end

  subgraph fn["cactus-functions"]
    pods["function pods"]
  end

  api -->|"docker build, tcp :2375"| bld
  bld -->|"push via localhost:30500 proxy"| reg
  api -->|"create pod, attach (kube-apiserver)"| pods
  pods -.->|"image pull, NodePort"| reg
```

| Namespace | Holds | Why separate |
|---|---|---|
| release | API, Postgres, Redis, SeaweedFS, OpenBao, registry, bootstrap Jobs | one `helm uninstall` removes it |
| `builder.namespace` (`cactus-build`) | privileged docker-in-docker builder | a container escape is a node compromise: it holds no secrets and only the API can reach it |
| `functions.namespace` (`cactus-functions`) | function pods | untrusted code: restricted Pod Security, default-deny network, quota |

The two extra namespaces have fixed names (values), so run one release per cluster or rename them.

## 2. Install sequence

```mermaid
sequenceDiagram
  autonumber
  participant H as helm install --wait
  participant D as data services
  participant J as OpenBao Job
  participant K as Kubernetes Secrets
  participant A as API pod
  participant I as base-image Job
  participant B as builder + registry

  H->>K: credentials Secret (generated, kept on upgrade)
  H->>D: postgres, redis, seaweedfs, openbao start
  H->>A: create Deployment
  A-->>A: waits (CreateContainerConfigError): Secret openbao-api missing
  J->>D: bao operator init, unseal, enable KV v2, write policy
  J->>K: write openbao-keys and openbao-api
  K-->>A: Secret exists, pod starts
  H->>I: create Job
  I->>B: docker build base image, push to localhost:30500
  A-->>H: ready, helm returns
  Note over H: helm test hits /healthz
```

Why the Jobs are plain resources and not Helm hooks: a `post-install` hook only runs after `--wait`
sees the API ready, but the API pod cannot become ready until the OpenBao Job has written its Secret.
Each Job is named after the release revision (`<name>-openbao-bootstrap-<revision>`), because a finished
Job's spec is immutable; they delete themselves after an hour (`ttlSecondsAfterFinished`).

Both Jobs are idempotent: the OpenBao Job only creates what is missing (init, mount, policy, API token), and
the base-image Job rebuilds and pushes the same tag.

## 3. Credentials and secrets

```mermaid
flowchart TD
  v["values: credentials.existingSecret"] -->|set| ex["your Secret"]
  v -->|empty| gen["chart renders &lt;release&gt;-credentials<br/>lookup keeps existing values,<br/>randAlphaNum for new ones<br/>helm.sh/resource-policy: keep"]
  ex --> use
  gen --> use["admin-token, pass-key, postgres-password,<br/>store-password, s3-access-key, s3-secret-key"]
  use --> api[API env]
  use --> pg[Postgres]
  use --> s3[SeaweedFS + registry]
  job["OpenBao Job"] --> keys["&lt;release&gt;-openbao-keys<br/>unseal-key, root-token"]
  job --> apitok["&lt;release&gt;-openbao-api<br/>CMAESTRO_OPENBAO_*"]
  apitok --> api
  keys -->|unseal-key only| side["unsealer sidecar"]
```

| Secret | Created by | Keys | Used by |
|---|---|---|---|
| `<release>-credentials` | chart (`lookup`) or you | `admin-token`, `pass-key`, `postgres-password`, `store-password`, `s3-access-key`, `s3-secret-key`, `clickhouse-password` if used | API, Postgres, store, ClickHouse, SeaweedFS, registry |
| `<release>-openbao-keys` | OpenBao Job | `unseal-key`, `root-token` | bootstrap Job (both), sidecar (unseal key only) |
| `<release>-openbao-api` | OpenBao Job | `CMAESTRO_OPENBAO_ADDR`, `_TOKEN`, `_MOUNT` | API (`envFrom`, required) |

`lookup` returns nothing under `helm template` and in some GitOps tools, so each render would generate new
values there. Create the Secret yourself and set `credentials.existingSecret` for those.

## 4. Network matrix

Enforced by NetworkPolicies, which need a CNI that implements them (k3s does).

| From | To | Allowed | Policy |
|---|---|---|---|
| anything with a route to the API Service | API `:8080` | yes (the API's own auth applies) | none: this is the exposed surface |
| pods labelled `cactus.dev/platform-client` (API, OpenBao Job) | OpenBao `:8200` | yes | `<release>-openbao` |
| any other pod | OpenBao | **no** | same |
| pods labelled `cactus.dev/builder-client` in the release namespace (API, base-image Job) | builder `:2375` | yes | `builder` in `cactus-build` |
| any other pod | builder | **no** | same |
| builder | registry `:5000` | yes | `builder` |
| builder | internet | yes, except `10/8`, `172.16/12`, `192.168/16`, `169.254/16` | `builder` |
| builder | kube-dns `:53` | yes | `builder` |
| function pods | anything | **no**, except the two rows below | `default-deny` |
| `network: cactus` and `full` function pods | API `:8080` and DNS | yes | `allow-cactus-api` |
| `network: full` function pods | internet and DNS, never cluster ranges | yes | `allow-internet-for-full` |
| nodes | registry, NodePort `registry.nodePort` | yes | none: restrict it at your firewall |

No function pod accepts connections from the network: the API reaches them through `kubectl attach`, which goes
through the kube-apiserver.

## 5. RBAC

| Subject | Where | May |
|---|---|---|
| ServiceAccount `<release>-api` | `functions.namespace` (Role `cactus-function-runner`) | create, get, list, patch, delete `pods` and `secrets`; create, get `pods/attach`; get, list `pods` of `metrics.k8s.io` |
| ServiceAccount `<release>-bootstrap` | release namespace | get, create, patch, update `secrets` |
| builder, registry, OpenBao pods | | no service-account token mounted |

The API has no cluster-wide permissions.

## 6. Request flows

What these two mean for the cluster:

```mermaid
sequenceDiagram
  participant U as CLI
  participant A as API
  participant S as SeaweedFS
  participant B as builder
  participant R as registry
  U->>A: upload project (admin or API token)
  A->>S: store source archive
  A->>B: docker build (DOCKER_HOST tcp :2375)
  B->>B: FROM localhost:30500/cmaestro-python:3.12
  B->>R: push function image, via the :30500 proxy
```

```mermaid
sequenceDiagram
  participant C as caller
  participant A as API
  participant K as kube-apiserver
  participant N as node
  participant R as registry
  participant P as function pod
  C->>A: GET /run/{project}/{alias}
  A->>K: create pod in cactus-functions
  K->>N: schedule
  N->>R: pull localhost:30500/image (NodePort)
  N->>P: start
  A->>P: attach, send arguments, read output (via kube-apiserver)
  A-->>C: output as response
```

Image names use `localhost:<registry.nodePort>` because the nodes' container runtime cannot resolve cluster
DNS and only allows plain HTTP on localhost. The builder sees the same name through a `socat` sidecar that
forwards to the registry Service.

## 7. Chart resources

| Template | Creates |
|---|---|
| `credentials.yaml` | Secret `<release>-credentials` (skipped with `credentials.existingSecret`) |
| `api.yaml` | ServiceAccount, Deployment (1 replica, `Recreate`), Service, Ingress (optional) |
| `clickhouse.yaml` | only with `clickhouse.enabled`: Service, StatefulSet and NetworkPolicy: only the API may reach it |
| `metrics.yaml` | only with `telemetry.metrics.enabled`: a Service for Prometheus, and a ServiceMonitor if asked |
| `store.yaml` | Service, Deployment without a volume and NetworkPolicy: only the API may reach it |
| `postgres.yaml` `redis.yaml` `seaweedfs.yaml` | Service + StatefulSet with a volume claim template each (Redis also a ConfigMap) |
| `openbao.yaml` | ConfigMap (config + policy), Service, NetworkPolicy, StatefulSet with the unsealer sidecar |
| `registry.yaml` | ConfigMap, Deployment (bucket-creating init container), ClusterIP Service, NodePort Service |
| `builder.yaml` | Namespace, NetworkPolicy, Service, StatefulSet (dockerd + registry proxy) |
| `functions.yaml` | Namespace, NetworkPolicies, ResourceQuota, LimitRange, Role, RoleBinding |
| `bootstrap.yaml` | ServiceAccount + Role + RoleBinding, OpenBao Job, base-image ConfigMap + Job |
| `tests/test-api.yaml` | `helm test`: `curl /healthz` |

Naming: resources are `<fullname>-<component>`, where `fullname` is the release name (or `<release>-cactus`
if it does not contain "cactus"). Selector labels are `app.kubernetes.io/{name,instance,component}`.

## 8. Values reference (main knobs)

| Value | Default | Effect |
|---|---|---|
| `api.image.repository` / `.tag` / `.pullPolicy` | `cmaestro-api` / `latest` / `IfNotPresent` | the API image (private module: build it yourself) |
| `api.extraEnv` | `[]` | extra API environment |
| `service.type` / `.port` / `.annotations` | `ClusterIP` / `80` | how the API Service is exposed |
| `ingress.enabled` / `.className` / `.host` / `.tls.*` | `false` | Ingress; empty host matches any host |
| `publicUrl` | `""` | `CMAESTRO_PUBLIC_URL`; defaults to `https://<ingress.host>` |
| `functionsDomain`, `ingress.functionsTlsSecretName` | `""` | `CMAESTRO_FUNCTIONS_DOMAIN`, and a rule for every name below it |
| `ingress.domains` | `[]` | hosts of projects that the ingress lets through |
| `credentials.existingSecret` | `""` | bring your own credentials Secret |
| `persistence.storageClass` | `""` | cluster default |
| `<service>.enabled` | `true` | `false` to use `<service>.external` instead |
| `postgres.external.*` | | `host`, `port`, `existingSecret`, `passwordKey` |
| `redis.external.endpoint` | | `host:port` |
| `store.memory` / `.timeout` | `512mb` / `250ms` | size of the store of cached replies, sessions and settings; how long one operation may take |
| `clickhouse.enabled` / `.external.url` | `false` / | ClickHouse for past calls, traces and logs: the bundled one, or your own |
| `telemetry.metrics.enabled` / `.port` | `false` / `9090` | metrics for Prometheus, on a port without authentication |
| `telemetry.otlp.endpoint` | | an OpenTelemetry collector that gets the traces as well |
| `store.external.endpoint` / `.existingSecret` | | `host:port` of a Redis with `maxmemory-policy volatile-lru`, and its password |
| `seaweedfs.external.*` | | `endpoint`, `existingSecret`, `accessKeyKey`, `secretKeyKey` |
| `openbao.autoUnseal` | `true` | keep the unseal key in a Secret and unseal on restart |
| `openbao.external.existingSecret` | | Secret with `CMAESTRO_OPENBAO_ADDR`, `_TOKEN`, `_MOUNT` |
| `registry.nodePort` | `30500` | image name prefix `localhost:<nodePort>`; schema allows 30000 to 32767 |
| `registry.baseImage.push` | `true` | push the Python runtime base image after install |
| `builder.enabled` / `.nodeSelector` / `.external.dockerHost` | `true` | pin the privileged builder to a dedicated node pool |
| `functions.quota.*` | 200 pods, 64Gi, 64 CPU | namespace quota |
| `<service>.persistence.size` | see `values.yaml` | volume sizes |

## 9. Operating it

**Upgrade:** `helm upgrade cactus deploy/helm/cactus -n cactus --reuse-values --wait`. Credentials are kept by
`lookup`. A new Job pair is created per revision.

**Uninstall:** `helm uninstall cactus -n cactus`. The credentials Secret and the PVCs stay. For a clean slate delete
the Secret, the PVCs (`data-<release>-*`) and the `cactus-build` and `cactus-functions` namespaces together;
reinstalling with the old volumes but new passwords breaks Postgres.

**Get the admin token:**
`kubectl -n cactus get secret cactus-credentials -o jsonpath='{.data.admin-token}' | base64 -d`

### Troubleshooting

| Symptom | Likely cause | Check |
|---|---|---|
| API pod `CreateContainerConfigError` | OpenBao Job has not written `<release>-openbao-api` yet | `kubectl -n cactus logs job/<release>-openbao-bootstrap-<n> -c openbao-init` |
| OpenBao Job: "initialized but the Secret ... is missing" | keys Secret lost after init | README, Recovery: delete the OpenBao PVC and pod (project secrets are lost) |
| OpenBao pod ready but API calls fail after a restart | sealed and `openbao.autoUnseal=false` | `kubectl exec <release>-openbao-0 -- bao status`; unseal manually |
| Base-image Job loops on `docker info` | builder not ready, or the Job pod lacks `cactus.dev/builder-client` | `kubectl -n cactus-build get pods`; NetworkPolicy `builder` |
| Function pod `ImagePullBackOff` on `localhost:30500/...` | NodePort not reachable from the node, or base image not pushed | `kubectl -n cactus logs job/<release>-base-image-<n>`; registry NodePort Service |
| Builds cannot reach PyPI | builder egress blocked | `kubectl -n cactus-build get networkpolicy builder -o yaml`; cluster CNI support |
| Everything fine but `helm template` shows different passwords each time | `lookup` is empty offline | set `credentials.existingSecret` |
| `helm install` fails: namespace already exists | `cactus-build` or `cactus-functions` is owned by another release | rename via `builder.namespace` / `functions.namespace` |

## 10. Known limits

- One API replica: live logs and the warm instance pool are in memory.
- The builder is privileged and runs project build steps; the registry has no authentication and its NodePort is open on every node.
- OpenBao's API token is periodic (768h): renew it before 32 days (`bao token renew`) or it expires.
- Single-node OpenBao with one unseal key kept in a Secret: use an external OpenBao for production.
- The chart has been linted and rendered, and `helm test` is included, but it has not yet been run end to end on a cluster by this repo's tests.
