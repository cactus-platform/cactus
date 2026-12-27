# cactus Helm chart

One chart installs the whole platform: the API, Postgres, Redis and the store (a second Redis), SeaweedFS (S3), OpenBao, the
image registry, the image builder and the namespace where function pods run. It replaces the
ordered `kubectl apply` steps and `*-secrets.sh` / `openbao-init.sh` / `push-base.sh` scripts of
`cmaestro-setup/` (which stay as the reference for what each piece does).

## Quickstart (local)

```sh
GH_TOKEN=... ./deploy/quickstart.sh     # k3d, API image, helm install
```

See the top-level README. It uses `values-quickstart.yaml` and its own k3d cluster only.

## Install on a cluster

The API image needs the private `cmaestro-core` module to build, so build and publish it first
(see `cmaestro-api/Dockerfile`), to a registry your nodes can pull from. Then:

```sh
helm upgrade --install cactus deploy/helm/cactus -n cactus --create-namespace \
  --set api.image.repository=<registry>/cmaestro-api --set api.image.tag=<tag> \
  --wait --timeout 15m
helm test cactus -n cactus
kubectl -n cactus get secret cactus-credentials -o jsonpath='{.data.admin-token}' | base64 -d
```

Technical reference with diagrams (components, install sequence, secrets, network matrix, RBAC,
troubleshooting): [docs/architecture.md](docs/architecture.md). Picture version: `architecture.html`. To install step by step, start with
[Install with Helm](https://github.com/cactus-platform/cactus/blob/main/docs/deploy/helm.md) and the
[production checklist](https://github.com/cactus-platform/cactus/blob/main/docs/deploy/production.md).

## What is installed where

| Namespace | What |
|---|---|
| release namespace | API, Postgres, Redis, the store, SeaweedFS, OpenBao, registry, bootstrap Jobs |
| `builder.namespace` (`cactus-build`) | the privileged docker-in-docker builder, alone, with a NetworkPolicy |
| `functions.namespace` (`cactus-functions`) | function pods: restricted Pod Security, default-deny network, quota |

The two extra namespaces have fixed names, so install one release per cluster, or give
each release its own names.

## Exposing the API

Nothing is exposed by default (`service.type: ClusterIP`). The API serves the admin API, the
function endpoints (`/run/...`) and the webhook on one port, so exposing it exposes all three.

| Need | Set |
|---|---|
| Ingress (TLS with your controller) | `ingress.enabled=true`, `ingress.className`, `ingress.host`, `ingress.tls.*` |
| Cloud load balancer, no ingress controller | `service.type=LoadBalancer` (`service.annotations`) |
| Just try it | `kubectl -n cactus port-forward svc/cactus-api 8080:80` |
| Functions at `<project>--<environment>.fn.example.com` | `functionsDomain`, `ingress.functionsTlsSecretName` |
| Domains of projects (`cactus domain add`) | `ingress.domains`, a list of `host` and `secretName` |

`CMAESTRO_PUBLIC_URL` defaults to `https://<ingress.host>`; set `publicUrl` otherwise. GitHub can
only call the webhook if the API is reachable from the internet; locally that takes a tunnel.
The admin API needs a token, and functions are public unless they say otherwise: use TLS, and restrict
the API by source IP if you can.
The registry NodePort (`registry.nodePort`) is for the nodes: never expose it.

## Using your own services

Each service has `enabled` and an `external` block:

```yaml
postgres: { enabled: false, external: { host: db.example.com, existingSecret: pg, passwordKey: password } }
redis:    { enabled: false, external: { endpoint: redis.example.com:6379 } }
store:    { enabled: false, external: { endpoint: store.example.com:6379, existingSecret: my-store } }
seaweedfs: { enabled: false, external: { endpoint: https://s3.example.com, existingSecret: s3 } } # keys accessKey, secretKey
clickhouse: { external: { url: "http://clickhouse.example.com:8123", user: cactus, existingSecret: ch } } # optional, as is the bundled one
openbao:  { enabled: false, external: { existingSecret: bao } }   # CMAESTRO_OPENBAO_ADDR / _TOKEN / _MOUNT
registry: { enabled: false, external: { endpoint: localhost:30500 } }
builder:  { enabled: false, external: { dockerHost: "tcp://builder:2375" } }
```

## Watching calls

`clickhouse.enabled=true` installs ClickHouse, which keeps past calls, traces, logs and usage.
`telemetry.metrics.enabled=true` serves metrics for Prometheus on a Service of their own.
`telemetry.otlp.endpoint` also sends traces to an OpenTelemetry collector. All are off by default, and
nothing about a call is kept before an admin turns on the telemetry settings: see
[docs/observability.md](https://github.com/cactus-platform/cactus/blob/main/docs/observability.md). `telemetry.usage_every` needs the cluster's
metrics-server.

## Schedules and queues

`scheduler.enabled=true` installs the scheduler, which starts functions with `cron` and `queue` triggers. Without it a
deploy refuses them. Build its image from the
[cmaestro-scheduler](https://github.com/cactus-platform/cmaestro-scheduler) repository, and name it in `scheduler.image`. It uses the
Postgres of the API, in a schema of its own, and only the API can reach it.

## Credentials

Generated at first install (`<release>-credentials`: admin token, pass key, passwords of Postgres, the store and ClickHouse, the scheduler's token, S3 keys) and
reused on upgrade. The Secret is **kept on `helm uninstall`**, because the volumes that
outlive the release hold data protected by those passwords: delete it, the PVCs and the
namespaces together for a clean start. `helm template` and GitOps tools that cannot `lookup`
the cluster would generate new values on every render: for those, create the Secret yourself and
set `credentials.existingSecret` (keys `admin-token`, `pass-key` (32 characters or more), `postgres-password`, `store-password`,
`s3-access-key`, `s3-secret-key`, `clickhouse-password` with `clickhouse.enabled`, and `scheduler-token` with `scheduler.enabled`).

## OpenBao

A Job initializes and unseals it, enables KV v2, installs the cactus policy and creates the API's
token (Secret `<release>-openbao-api`). The API pod waits for that Secret.

- The unseal key and root token are stored in Secret `<release>-openbao-keys`, and a sidecar
  unseals after restarts (`openbao.autoUnseal`). Convenient for a first cluster, weak for
  production: anyone who can read Secrets in the namespace can read all project secrets. Use
  an external OpenBao/Vault for production.
- The API token is periodic (768h, as in `cmaestro-setup`): renew it (`bao token renew`) before
  32 days, or it expires.
- **Recovery:** if the keys Secret is lost while OpenBao is initialized, the Job cannot continue.
  Delete the OpenBao PVC (`data-<release>-openbao-0`) and its pod to start over: its project
  secrets are lost.

## Known limits

- One API replica: live logs and the warm pool are in memory.
- The builder is privileged and runs project build steps; the registry has no authentication.
- Not verified end to end by this repo's tests yet: run `helm test` after installing.
