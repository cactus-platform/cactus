#!/usr/bin/env bash
# Local development: starts the backing services and runs the API at
# https://api.cactus.localhost (portless).
#
#   ./run.sh          start everything and run the API (Ctrl-C stops the API)
#   ./run.sh --history  the same, with ClickHouse to keep past calls and logs
#   ./run.sh down     stop the backing services, keeping their data
#   ./run.sh reset    stop them and DELETE their data
#
# With the scheduler (cron and queues): it is built from ../scheduler, or from the
# directory in CACTUS_SCHEDULER_SRC. Without one, the API runs without.
#
# Needs docker with compose, go, python3, curl, openssl and portless with its
# proxy running (portless proxy start). It does not read .env or touch any cluster.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
STATE="$ROOT/.cactus-dev"
BASE_IMAGE="localhost:5001/cmaestro-python:3.12"

die() { printf 'run.sh: %s\n' "$*" >&2; exit 1; }
log() { printf '==> %s\n' "$*"; }
compose() { docker compose -f "$ROOT/devtools/dev/docker-compose.yaml" "$@"; }

wait_for() { # name, command...
  local name=$1; shift
  for _ in $(seq 1 60); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done
  die "$name did not become ready (docker compose -p cactus-dev logs)"
}

case "${1:-up}" in
  up) ;;
  --history) COMPOSE_PROFILES=history; export COMPOSE_PROFILES ;;
  down) compose --profile history down; exit 0 ;;
  reset) compose --profile history down -v; rm -rf "$STATE"; exit 0 ;;
  help | -h | --help) sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
  *) die "unknown command '$1' (try ./run.sh help)" ;;
esac

for tool in docker go python3 node curl openssl portless; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is required"
done
docker info >/dev/null 2>&1 || die "docker is not running"

API="$(portless get api.cactus)"
S3="$(portless get seaweedfs.cactus)"
BAO="$(portless get openbao.cactus)"
if portless list 2>/dev/null | grep -qF "$API "; then
  die "$API is already in use (another run.sh, or the smoke test)"
fi
if [ -n "$(docker ps -q --filter label=com.docker.compose.project=cactus)" ]; then
  die "the smoke test's services are running (compose project 'cactus'); wait for it to finish"
fi

log "starting services"
compose up -d

# name the HTTP services; the names are removed again when this script exits
published() { compose port "$1" "$2" | awk -F: '{print $NF}'; }
unalias() {
  portless alias --remove seaweedfs.cactus >/dev/null 2>&1 || true
  portless alias --remove openbao.cactus >/dev/null 2>&1 || true
  [ -z "${COMPOSE_PROFILES:-}" ] || portless alias --remove clickhouse.cactus >/dev/null 2>&1 || true
}
SCHEDULER_PID=""
finish() {
  [ -z "$SCHEDULER_PID" ] || kill "$SCHEDULER_PID" 2>/dev/null || true
  unalias
}
trap finish EXIT
portless alias seaweedfs.cactus "$(published seaweedfs 8333)" --force >/dev/null
portless alias openbao.cactus "$(published openbao 8200)" --force >/dev/null

wait_for postgres compose exec -T postgres pg_isready -U cactus
wait_for redis compose exec -T redis redis-cli ping
wait_for store compose exec -T store redis-cli ping
wait_for seaweedfs curl -sf -o /dev/null "http://127.0.0.1:$(published seaweedfs 8333)/healthz"
wait_for registry curl -sf "http://127.0.0.1:5001/v2/"
wait_for openbao curl -sf "$BAO/v1/sys/health" # reached through portless: fails if its proxy is down

if [ -n "${COMPOSE_PROFILES:-}" ]; then
  HISTORY="$(portless get clickhouse.cactus)"
  portless alias clickhouse.cactus "$(published clickhouse 8123)" --force >/dev/null
  wait_for clickhouse curl -sf "$HISTORY/ping"
  export CMAESTRO_CLICKHOUSE_URL="$HISTORY" CMAESTRO_CLICKHOUSE_USER=cactus CMAESTRO_CLICKHOUSE_PASSWORD=cactus
fi

log "publishing the runtime base image"
docker build -q -t "$BASE_IMAGE" "$ROOT/cmaestro-registry/dockerfiles/python3.12/base" >/dev/null
docker push -q "$BASE_IMAGE" >/dev/null

# one admin token per checkout, kept out of git
mkdir -p "$STATE"
if [ ! -s "$STATE/admin-token" ]; then
  (umask 077 && openssl rand -hex 32 >"$STATE/admin-token")
fi
if [ ! -s "$STATE/pass-key" ]; then
  (umask 077 && openssl rand -hex 32 >"$STATE/pass-key")
fi

export CMAESTRO_SQL_ENDPOINT=127.0.0.1 CMAESTRO_SQL_PORT=25432 CMAESTRO_SQL_USER=cactus CMAESTRO_SQL_PASSWD=cactus
export CMAESTRO_KEYVAL_ENDPOINT=127.0.0.1:26379 CMAESTRO_KEYVAL_USERNAME=default CMAESTRO_KEYVAL_PASSWORD=unused
export CMAESTRO_STORE_ENDPOINT=127.0.0.1:26380
export CMAESTRO_ARTIFACT_ENDPOINT="$S3" CMAESTRO_ARTIFACT_ACCESS_KEY=cactus CMAESTRO_ARTIFACT_SECRET_KEY=cactus-dev-secret
export CMAESTRO_REGISTRY_ENDPOINT=localhost:5001
export CMAESTRO_OPENBAO_ADDR="$BAO" CMAESTRO_OPENBAO_TOKEN=cactus-dev
export CMAESTRO_SANDBOX=docker CMAESTRO_PUBLIC_URL="$API"
CMAESTRO_ADMIN_TOKEN="$(cat "$STATE/admin-token")"
CMAESTRO_PASS_KEY="$(cat "$STATE/pass-key")"
export CMAESTRO_ADMIN_TOKEN CMAESTRO_PASS_KEY

log "building the API"
(cd "$ROOT/cmaestro-api" && go build -o "$STATE/api" ./cmd/api)

SCHEDULER_SRC="${CACTUS_SCHEDULER_SRC:-$ROOT/../scheduler}/cmaestro-scheduler"
if [ -d "$SCHEDULER_SRC/cmd/scheduler" ]; then
  SCHEDULER="$(portless get scheduler.cactus)"
  log "building and starting the scheduler (its output is in .cactus-dev/scheduler.log)"
  (cd "$SCHEDULER_SRC" && go build -o "$STATE/scheduler" ./cmd/scheduler)
  if [ ! -s "$STATE/scheduler-token" ]; then
    (umask 077 && openssl rand -hex 32 >"$STATE/scheduler-token")
  fi
  CMAESTRO_SCHEDULER_TOKEN="$(cat "$STATE/scheduler-token")"
  export CMAESTRO_SCHEDULER_TOKEN CMAESTRO_SCHEDULER_URL="$SCHEDULER"
  # Both ways go through portless. It tries again until the API answers.
  CMAESTRO_API_URL="$API" CMAESTRO_SQL_DATABASE="${CMAESTRO_SQL_DATABASE:-platform.cmaestro}" portless scheduler.cactus "$STATE/scheduler" >"$STATE/scheduler.log" 2>&1 &
  SCHEDULER_PID=$!
else
  log "no scheduler in $SCHEDULER_SRC: functions with cron or queue triggers cannot be deployed"
fi

cat <<INFO

API:  $API
In another terminal, to use the CLI against it:
  export CACTUS_API=$API CACTUS_TOKEN=\$(cat .cactus-dev/admin-token)
  \$(devtools/cli.sh) help

INFO
# Containers do not know the .localhost names, so functions reach the API by its port.
# shellcheck disable=SC2016 # PORT is given by portless
portless api.cactus sh -c 'CMAESTRO_FUNCTIONS_API="http://host.docker.internal:$PORT" exec "$0"' "$STATE/api"
