---
description: Upgrade the platform, back it up, and remove it.
---

# Upgrades and backups

## Upgrade

Back up first. Build and push the new [API image](helm.md#1-build-the-api-image), change its tag in your values, then:

```sh
helm upgrade cactus deploy/helm/cactus -n cactus -f my-values.yaml --wait --timeout 15m
helm test cactus -n cactus
```

- Generated passwords are kept.
- The API adds missing tables and columns by itself when it starts. There are no down migrations: to go back to an older version
  after a schema change, restore the backup.
- There is one replica, so expect a short interruption. The API lets calls in progress finish for 15 seconds, and WebSocket
  clients have to connect again.
- Functions are not rebuilt.

## Back up

| Data | Where | Without it |
|---|---|---|
| **Postgres** | volume | projects, releases, users and settings are gone |
| **OpenBao**, and its Secret `cactus-openbao-keys` | volume and Secret | all project secrets are gone |
| **SeaweedFS** | volume | sources and function images are gone; projects must be deployed again |
| **`cactus-credentials`** | Secret | the volumes cannot be opened |
| ClickHouse, if used | volume | the history of calls is gone |
| Redis | volume | build statuses are forgotten |
| Store | memory | nothing: it only holds what may be lost |

Postgres, with the default names:

```sh
kubectl -n cactus exec cactus-postgres-0 -- pg_dump -U cmaestrodbusr -Fc cmaestro > cactus.dump
```

For the others, use volume snapshots. Take them close together, because Postgres refers to images that SeaweedFS holds.

{% hint style="info" %}
The backup of `cactus-openbao-keys` opens every project's secrets. Keep it apart from the backup of the volume.
{% endhint %}

## Remove

```sh
helm uninstall cactus -n cactus
```

The volumes and `cactus-credentials` stay on purpose. For a clean start, delete these **together**: the Secrets, the volume claims
`data-cactus-*`, and the namespaces `cactus-build` and `cactus-functions`. New passwords do not open old volumes.
