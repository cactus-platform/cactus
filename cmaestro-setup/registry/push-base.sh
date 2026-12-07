#!/usr/bin/env bash
# Builds the Python runtime base image and pushes it to the platform registry through a
# temporary port-forward, as <registry>/cmaestro-python:<version>. Function images are
# built FROM it. Run once, and again when the base image changes.
#
#   ./push-base.sh [context]
set -euo pipefail
CTX=("${@:+--context=$1}")
HERE="$(cd "$(dirname "$0")" && pwd)"
PORT="${PUSH_PORT:-15500}"

kubectl "${CTX[@]}" -n cactus-registry port-forward svc/registry "$PORT:5000" >/dev/null &
PF=$!
trap 'kill $PF 2>/dev/null' EXIT
for _ in $(seq 1 30); do curl -sf "http://localhost:$PORT/v2/" >/dev/null && break; sleep 1; done

IMAGE="localhost:$PORT/cmaestro-python:3.12"
docker build -q -t "$IMAGE" "$HERE/../../cmaestro-registry/dockerfiles/python3.12/base" >/dev/null
docker push "$IMAGE"
echo "pushed cmaestro-python:3.12; functions reference it as localhost:30500/cmaestro-python:3.12" >&2
