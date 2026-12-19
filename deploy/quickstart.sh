#!/usr/bin/env bash
# Local Kubernetes quickstart: a k3d cluster with the whole platform in it, the API at
# https://api.cactus-k8s.localhost (portless).
#
#   ./deploy/quickstart.sh          create the cluster, build the API image, install the chart
#   ./deploy/quickstart.sh down     delete the cluster and the portless name
#
# Needs docker, k3d, helm, kubectl, curl and portless with its proxy running
# (portless proxy start), and GH_TOKEN: a GitHub token that can read
# github.com/cactus-platform/cmaestro-core, the private module the API image is built from.
# It only ever talks to its own cluster (context k3d-$CLUSTER), never to your current one.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CHART="$ROOT/deploy/helm/cactus"
STATE="$ROOT/.cactus-k8s"
CLUSTER="${CACTUS_K3D_CLUSTER:-cactus}"
CTX="k3d-$CLUSTER"
RELEASE=cactus
NS=cactus
IMAGE="cmaestro-api:dev"
HTTP_PORT="${CACTUS_HTTP_PORT:-8080}"
NAME="api.cactus-k8s"

die() { printf 'quickstart.sh: %s\n' "$*" >&2; exit 1; }
log() { printf '==> %s\n' "$*"; }

case "${1:-up}" in
  up) ;;
  down)
    portless alias --remove "$NAME" >/dev/null 2>&1 || true
    k3d cluster delete "$CLUSTER"
    rm -rf "$STATE"
    exit 0 ;;
  help | -h | --help) sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
  *) die "unknown command '$1' (try ./deploy/quickstart.sh help)" ;;
esac

for tool in docker k3d helm kubectl curl portless; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is required"
done
docker info >/dev/null 2>&1 || die "docker is not running"
[ -n "${GH_TOKEN:-}" ] || die "GH_TOKEN is required: the API image is built from the private cmaestro-core module"

URL="$(portless get "$NAME")"
if k3d cluster list "$CLUSTER" >/dev/null 2>&1; then
  log "cluster $CLUSTER already exists"
else
  log "creating the k3d cluster $CLUSTER (ingress on 127.0.0.1:$HTTP_PORT)"
  k3d cluster create "$CLUSTER" --wait -p "127.0.0.1:$HTTP_PORT:80@loadbalancer"
fi

log "building the API image"
(cd "$ROOT" && docker build -q -f cmaestro-api/Dockerfile --secret id=gh_token,env=GH_TOKEN -t "$IMAGE" .) >/dev/null
k3d image import "$IMAGE" -c "$CLUSTER" >/dev/null

log "installing the chart (first start pulls several images: allow a few minutes)"
helm --kube-context "$CTX" upgrade --install "$RELEASE" "$CHART" -n "$NS" --create-namespace \
  -f "$CHART/values-quickstart.yaml" \
  --set api.image.repository=cmaestro-api --set api.image.tag=dev --set api.image.pullPolicy=Never \
  --set publicUrl="$URL" \
  --wait --timeout 15m

portless alias "$NAME" "$HTTP_PORT" --force >/dev/null

mkdir -p "$STATE"
(umask 077 && kubectl --context "$CTX" -n "$NS" get secret "$RELEASE-credentials" \
  -o jsonpath='{.data.admin-token}' | base64 -d >"$STATE/admin-token")

log "checking the API"
for _ in $(seq 1 30); do curl -sf -o /dev/null "$URL/healthz" && break; sleep 1; done
curl -sf -o /dev/null "$URL/healthz" || die "the API does not answer at $URL (kubectl --context $CTX -n $NS get pods)"

cat <<INFO

API:  $URL   (docs: $URL/docs)
In another terminal, to use the CLI against it:
  export CACTUS_API=$URL CACTUS_TOKEN=\$(cat .cactus-k8s/admin-token)
  (cd cli && go run ./cmd/cactus help)

Stop it with: ./deploy/quickstart.sh down
INFO
