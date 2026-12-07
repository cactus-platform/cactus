#!/usr/bin/env bash
# Copies the SeaweedFS S3 credentials into the registry's namespace (a Secret
# cannot be read across namespaces). Run once, after seaweedfs-secrets.sh.
#
#   ./registry-secrets.sh [context]
set -euo pipefail
CTX=("${@:+--context=$1}")
k() { kubectl "${CTX[@]}" "$@"; }

ACCESS="$(k -n cmaestro-db get secret seaweedfs-s3-credentials -o jsonpath='{.data.accessKey}' | base64 -d)"
SECRET="$(k -n cmaestro-db get secret seaweedfs-s3-credentials -o jsonpath='{.data.secretKey}' | base64 -d)"
k get ns cactus-registry >/dev/null 2>&1 || k create ns cactus-registry >/dev/null
k -n cactus-registry create secret generic registry-s3 \
  --from-literal=accessKey="$ACCESS" --from-literal=secretKey="$SECRET" \
  --dry-run=client -o yaml | k apply -f - >/dev/null
echo "Secret cactus-registry/registry-s3 written." >&2
