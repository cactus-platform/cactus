#!/usr/bin/env bash
# Sends a push like GitHub does: ./send.sh <address of on_github> [delivery id]
# GITHUB_SECRET is the secret of the environment. The same delivery id gives the same Run.
set -euo pipefail
: "${1:?the address of on_github}" "${GITHUB_SECRET:?the secret that was set with cactus env set}"
body='{"ref":"refs/heads/main","repository":{"full_name":"ada/engine"},"commits":[{"id":"a1"},{"id":"b2"}]}'
signature="$(printf %s "$body" | openssl dgst -sha256 -hmac "$GITHUB_SECRET" | sed 's/^.* //')"
curl -sS -X POST "$1" -H 'Content-Type: application/json' -H 'X-GitHub-Event: push' \
  -H "X-GitHub-Delivery: ${2:-$(uuidgen)}" -H "X-Hub-Signature-256: sha256=$signature" --data-binary "$body"
echo
