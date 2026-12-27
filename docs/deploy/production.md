---
description: What to change before real users depend on your installation.
---

# Production checklist

The chart's defaults give a platform that works, not one that is hardened.

## Must do

- [ ] **Use TLS.** Tokens travel in headers.
- [ ] **Restrict who reaches the API** if you can. The admin API, functions and the webhook share one address.
- [ ] **Block the registry's port** (`registry.nodePort`, 30500) at your firewall. The registry has no authentication and only the
  nodes need it.
- [ ] **Check that NetworkPolicy works** in your cluster. Function isolation depends on it.
- [ ] **Isolate the builder**, see below.
- [ ] **Handle OpenBao's keys**, see below.
- [ ] **Back up** Postgres, SeaweedFS and OpenBao, and [try a restore](upgrades-and-backups.md#back-up).
- [ ] **Give people their own tokens** and roles, and keep the admin token for emergencies.
- [ ] **Give functions a domain** that is not that of the API: see [Addresses](../build/addresses.md).
- [ ] **Review public functions.** `public` is the default. `GET /api/v1/functions` lists what exists.

## The builder

Images are built by Docker-in-Docker in a **privileged** pod that runs the build steps of your projects. Someone who escapes from
it controls the node. It has its own namespace, holds no secrets, and only the API can reach it. Also give it nodes of its own:

```yaml
builder:
  nodeSelector: { node-role.example.com/builder: "true" }
```

Or use a Docker host outside the cluster, with `builder.enabled: false` and `builder.external.dockerHost`.

## OpenBao

By default the unseal key and root token are kept in a Kubernetes Secret, so that OpenBao opens itself after a restart. Anyone who can read Secrets in
that namespace can then read every project's secrets. For production, use an OpenBao or Vault that you run separately:

```yaml
openbao:
  enabled: false
  external: { existingSecret: my-openbao }   # CMAESTRO_OPENBAO_ADDR, _TOKEN and _MOUNT
```

{% hint style="danger" %}
The API's token for the bundled OpenBao expires after 32 days unless it is renewed (`bao token renew`). When it expires, functions with
secrets no longer start and deploys that need one fail. Schedule the renewal.
{% endhint %}

## Credentials

`helm template` and many GitOps tools cannot see the cluster, so they would generate new passwords each time. Create the Secret yourself and
name it in `credentials.existingSecret`:

| Key | About |
|---|---|
| `admin-token` | 24 characters or more |
| `pass-key` | 32 or more; signs the identity of functions |
| `postgres-password`, `store-password` | |
| `s3-access-key`, `s3-secret-key` | |
| `clickhouse-password` | only with `clickhouse.enabled` |
| `scheduler-token` | 24 or more; only with `scheduler.enabled` |

To replace `pass-key` without refusing calls in progress, put the old one in `pass-key-previous` and restart the API.

## Sizing

| What | Default | Change with |
|---|---|---|
| all functions together | 200 pods, 64 CPU, 64 GiB | `functions.quota.*` |
| one function that says nothing | 500m CPU, 256 MiB | its `resources` |
| one function at most | 2 CPU, 2 GiB | the chart's LimitRange |
| idle instances of a function | 4, for 5 minutes | [`pool.*` settings](../settings.md) |

## What you cannot have yet

- **More than one API replica.** During a restart or an upgrade, calls fail for a moment and WebSockets close.
- Automatic cleanup of old images in the registry.

## See what happens

Turn on metrics and history before you need them:

```yaml
clickhouse: { enabled: true }
telemetry:
  metrics: { enabled: true, serviceMonitor: true }
```

Then set how long data is kept, as in [Watching calls](../observability.md#turning-it-on).
