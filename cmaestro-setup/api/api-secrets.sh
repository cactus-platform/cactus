#!/usr/bin/env bash
# Creates the Secret cactus-system/cmaestro-api from what already exists in the
# cluster, plus a fresh admin token. Run once, after the postgres and seaweedfs
# manifests are applied. The admin token is printed once: keep it, it is how you
# create the first API tokens (cactus token create).
#
#   ./api-secrets.sh [context]
set -euo pipefail
CTX=("${@:+--context=$1}")
k() { kubectl "${CTX[@]}" "$@"; }

ADMIN="$(openssl rand -hex 32)"
PASS_KEY="$(openssl rand -hex 32)" # signs what functions prove their identity with
SQL_USER="$(k -n cmaestro-db get configmap postgres-config -o jsonpath='{.data.POSTGRES_USER}')"
SQL_PASSWD="$(k -n cmaestro-db get secret postgres-credentials -o jsonpath='{.data.POSTGRES_PASSWORD}' | base64 -d)"
S3_ACCESS="$(k -n cmaestro-db get secret seaweedfs-s3-credentials -o jsonpath='{.data.accessKey}' | base64 -d)"
S3_SECRET="$(k -n cmaestro-db get secret seaweedfs-s3-credentials -o jsonpath='{.data.secretKey}' | base64 -d)"

k get ns cactus-system >/dev/null 2>&1 || k create ns cactus-system >/dev/null
# The redis of cmaestro-setup has no authentication; the API still requires the variables.
k -n cactus-system create secret generic cmaestro-api \
  --from-literal=CMAESTRO_ADMIN_TOKEN="$ADMIN" \
  --from-literal=CMAESTRO_PASS_KEY="$PASS_KEY" \
  --from-literal=CMAESTRO_SQL_USER="$SQL_USER" \
  --from-literal=CMAESTRO_SQL_PASSWD="$SQL_PASSWD" \
  --from-literal=CMAESTRO_ARTIFACT_ACCESS_KEY="$S3_ACCESS" \
  --from-literal=CMAESTRO_ARTIFACT_SECRET_KEY="$S3_SECRET" \
  --from-literal=CMAESTRO_KEYVAL_USERNAME=default \
  --from-literal=CMAESTRO_KEYVAL_PASSWORD=unused \
  --dry-run=client -o yaml | k apply -f - >/dev/null

echo "Secret cactus-system/cmaestro-api written." >&2
echo "admin token (shown once, keep it safe): $ADMIN"
