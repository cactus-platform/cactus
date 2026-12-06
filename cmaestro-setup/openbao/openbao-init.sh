#!/usr/bin/env bash
# One-time setup of the platform OpenBao, run by an operator with kubectl access.
#
#   ./openbao-init.sh [context]
#
# It initializes OpenBao, unseals it, enables KV v2 at secret/, installs the cactus
# policy and creates a token for the API, stored as the Secret cactus-system/cmaestro-openbao.
# The unseal key and the root token are printed ONCE on stdout of this script's last
# lines: store them in your password manager and never commit them. Single node, one
# unseal key: fine for a first cluster; use the 5/3 shares and auto-unseal for production.
set -euo pipefail

CTX=("${@:+--context=$1}")
NS=cmaestro-secrets
HERE="$(cd "$(dirname "$0")" && pwd)"
k() { kubectl "${CTX[@]}" -n "$NS" "$@"; }
bao() { k exec -i openbao-0 -- env BAO_ADDR=http://127.0.0.1:8200 ${BAO_TOKEN:+BAO_TOKEN=$BAO_TOKEN} bao "$@"; }

k wait --for=jsonpath='{.status.phase}'=Running pod/openbao-0 --timeout=180s

if bao status -format=json 2>/dev/null | grep -q '"initialized": true'; then
  echo "OpenBao is already initialized; nothing to do." >&2
  exit 0
fi

INIT="$(bao operator init -key-shares=1 -key-threshold=1 -format=json)"
UNSEAL="$(printf '%s' "$INIT" | python3 -c 'import json,sys; print(json.load(sys.stdin)["unseal_keys_b64"][0])')"
ROOT="$(printf '%s' "$INIT" | python3 -c 'import json,sys; print(json.load(sys.stdin)["root_token"])')"

bao operator unseal "$UNSEAL" >/dev/null
export BAO_TOKEN="$ROOT"
bao secrets enable -path=secret -version=2 kv >/dev/null
bao policy write cactus-api - < "$HERE/openbao-policy.hcl" >/dev/null
TOKEN="$(bao token create -policy=cactus-api -period=768h -display-name=cactus-api -format=json | python3 -c 'import json,sys; print(json.load(sys.stdin)["auth"]["client_token"])')"

kubectl "${CTX[@]}" get ns cactus-system >/dev/null 2>&1 || kubectl "${CTX[@]}" create ns cactus-system >/dev/null
kubectl "${CTX[@]}" -n cactus-system create secret generic cmaestro-openbao \
  --from-literal=CMAESTRO_OPENBAO_ADDR=http://openbao.cmaestro-secrets.svc:8200 \
  --from-literal=CMAESTRO_OPENBAO_TOKEN="$TOKEN" \
  --from-literal=CMAESTRO_OPENBAO_MOUNT=secret \
  --dry-run=client -o yaml | kubectl "${CTX[@]}" apply -f - >/dev/null

echo "OpenBao initialized. The API token is in Secret cactus-system/cmaestro-openbao (renew it before 32 days: bao token renew)." >&2
echo "KEEP THESE SAFE, they are not stored anywhere else:" >&2
echo "unseal key: $UNSEAL"
echo "root token: $ROOT"
