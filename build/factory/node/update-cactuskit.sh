#!/bin/sh
# Replaces the embedded copy of the cactuskit package.
#   ./update-cactuskit.sh node-v0.1.0 [path to the cactuskit repository]
set -eu
cd "$(dirname "$0")"
ref=${1:?usage: update-cactuskit.sh <git ref> [repository]}
repo=${2:-../../../../cactuskit}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git -C "$repo" archive "$ref" node | tar -x -C "$tmp"
(cd "$tmp/node" && npm install --no-audit --no-fund --silent && npm run --silent build)
rm -rf cactuskit
mkdir -p cactuskit/dist
cp "$tmp"/node/package.json "$tmp"/node/LICENSE cactuskit/
cp "$tmp"/node/dist/*.js cactuskit/dist/
echo "copied cactuskit $(node -p 'require("./cactuskit/package.json").version') from $ref"
