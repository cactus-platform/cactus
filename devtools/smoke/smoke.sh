#!/usr/bin/env bash
# End-to-end smoke test: upload a ZIP -> build images -> call the functions.
# Needs docker (with compose), go, curl, zip, python3 and node. Everything it starts is
# removed on exit. The scheduler is built from ../scheduler, or from CACTUS_SCHEDULER_SRC. Usage: devtools/smoke/smoke.sh [--keep]
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
WORK="$(mktemp -d)"
# Local services are reached by portless names (https://<service>.cactus-smoke.localhost);
# portless gives each app its $PORT, so nothing collides with a dev server. Postgres and
# Redis are not HTTP, and the docker daemon needs the registry on localhost: those keep ports.
command -v portless >/dev/null 2>&1 || { echo "SMOKE FAILED: portless is required (https://portless.sh)" >&2; exit 1; }
API="$(portless get api.cactus-smoke)"
S3="$(portless get seaweedfs.cactus-smoke)"
BAO="$(portless get openbao.cactus-smoke)"
GITHUB="$(portless get github.cactus-smoke)"
HISTORY="$(portless get clickhouse.cactus-smoke)"
METRICS="$(portless get metrics.cactus-smoke)"
SCHEDULER="$(portless get scheduler.cactus-smoke)"
SCHEDULER_SRC="${CACTUS_SCHEDULER_SRC:-$ROOT/../scheduler}/cmaestro-scheduler"
[ -d "$SCHEDULER_SRC/cmd/scheduler" ] || { echo "SMOKE FAILED: no scheduler in $SCHEDULER_SRC (set CACTUS_SCHEDULER_SRC)" >&2; exit 1; }
compose() { portless compose -f "$HERE/docker-compose.yaml" "$@"; }
# another smoke test may hold the name: stop here rather than test against it
if portless list 2>/dev/null | grep -qF "$API "; then
  echo "SMOKE FAILED: $API is already in use (another smoke test?); stop it first" >&2; exit 1
fi
KEEP=0; [ "${1:-}" = "--keep" ] && KEEP=1
API_PID=""
ADMIN="smoke-admin-token-$$-0123456789abcdef"
AUTHH="Authorization: Bearer $ADMIN"
export CACTUS_TOKEN="$ADMIN"
SCHEDULER_TOKEN="smoke-scheduler-token-$$-0123456789"
GH_PID=""
SCHEDULER_PID=""

log() { printf '\n==> %s\n' "$*"; }
fail() { printf '\nSMOKE FAILED: %s\n' "$*" >&2; [ -f "$WORK/api.log" ] && { echo '--- api log (tail) ---' >&2; tail -40 "$WORK/api.log" >&2; }; exit 1; }

cleanup() {
  if [ -n "$GH_PID" ]; then kill "$GH_PID" 2>/dev/null || true; fi
  if [ -n "$SCHEDULER_PID" ]; then kill "$SCHEDULER_PID" 2>/dev/null || true; fi
  if [ -n "$API_PID" ]; then kill "$API_PID" 2>/dev/null || true; wait "$API_PID" 2>/dev/null || true; fi
  portless alias --remove metrics.cactus-smoke >/dev/null 2>&1 || true
  if [ "$KEEP" = 0 ]; then
    compose down -v >/dev/null 2>&1 || true
    # only the functions built for this test: a dev server may run others
    docker ps -a --format '{{.ID}} {{.Image}}' | awk '$2 ~ /^localhost:15000\// {print $1}' | xargs -r docker rm -f >/dev/null 2>&1 || true
    rm -rf "$WORK"
  else
    echo "kept: infrastructure up, workdir $WORK"
  fi
}
trap cleanup EXIT

wait_for() { # name, command...
  local name=$1; shift
  for _ in $(seq 1 60); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done
  fail "$name did not become ready"
}

log "starting infrastructure"
compose up -d >/dev/null 2>&1 || fail "could not start the infrastructure (is the portless proxy running? portless proxy start)"
wait_for postgres compose exec -T postgres pg_isready -U smoke
wait_for redis compose exec -T redis redis-cli ping
wait_for store compose exec -T store redis-cli ping
wait_for seaweedfs curl -sf -o /dev/null "$S3/"
wait_for registry curl -sf "http://127.0.0.1:15000/v2/"
wait_for openbao curl -sf "$BAO/v1/sys/health"
wait_for clickhouse curl -sf "$HISTORY/ping"
SECRET_VALUE="sk_smoke_$$_topsecret"
# the secret is set through the API once the project exists (cactus env set)

log "building the python base image"
# function images are built FROM the base image in the registry the API is configured with
docker build -q -t localhost:15000/cmaestro-python:3.12 "$ROOT/cmaestro-registry/dockerfiles/python3.12/base" >/dev/null
docker push -q localhost:15000/cmaestro-python:3.12 >/dev/null || fail "could not push the base image"

log "building and starting the API"
(cd "$ROOT/cmaestro-api" && go build -o "$WORK/api" ./cmd/api)
(
  cd "$WORK"
  export CMAESTRO_ARTIFACT_ENDPOINT="$S3" CMAESTRO_ARTIFACT_ACCESS_KEY=smoke CMAESTRO_ARTIFACT_SECRET_KEY=smoke
  export CMAESTRO_SQL_ENDPOINT=127.0.0.1 CMAESTRO_SQL_PORT=15432 CMAESTRO_SQL_USER=smoke CMAESTRO_SQL_PASSWD=smoke
  export CMAESTRO_KEYVAL_ENDPOINT=127.0.0.1:16379 CMAESTRO_KEYVAL_USERNAME=smoke CMAESTRO_KEYVAL_PASSWORD=smoke
  export CMAESTRO_STORE_ENDPOINT=127.0.0.1:16380
  export CMAESTRO_CLICKHOUSE_URL="$HISTORY" CMAESTRO_CLICKHOUSE_USER=smoke CMAESTRO_CLICKHOUSE_PASSWORD=smoke CMAESTRO_METRICS_ADDR=127.0.0.1:19090
  export CMAESTRO_REGISTRY_ENDPOINT=localhost:15000
  export CMAESTRO_OPENBAO_ADDR="$BAO" CMAESTRO_ADMIN_TOKEN="$ADMIN" CMAESTRO_GITHUB_API="$GITHUB" CMAESTRO_OPENBAO_TOKEN=smoke CMAESTRO_ENV_REFRESH=1s
  export CMAESTRO_PASS_KEY="smoke-pass-key-$$-0123456789abcdef0123456789"
  export CMAESTRO_SCHEDULER_URL="$SCHEDULER" CMAESTRO_SCHEDULER_TOKEN="$SCHEDULER_TOKEN"
  # shellcheck disable=SC2016 # PORT is given by portless
  exec portless api.cactus-smoke sh -c 'CMAESTRO_FUNCTIONS_API="http://host.docker.internal:$PORT" exec ./api' >api.log 2>&1
) &
API_PID=$!
wait_for api curl -sf "$API/healthz"

log "building and starting the scheduler"
(cd "$SCHEDULER_SRC" && go build -o "$WORK/scheduler" ./cmd/scheduler)
(
  export CMAESTRO_API_URL="$API" CMAESTRO_SCHEDULER_TOKEN="$SCHEDULER_TOKEN" SCHEDULER_POLL=2s
  export CMAESTRO_SQL_ENDPOINT=127.0.0.1 CMAESTRO_SQL_PORT=15432 CMAESTRO_SQL_USER=smoke CMAESTRO_SQL_PASSWD=smoke
  export CMAESTRO_SQL_DATABASE="${CMAESTRO_SQL_DATABASE:-platform.cmaestro}"
  exec portless scheduler.cactus-smoke "$WORK/scheduler" >"$WORK/scheduler.log" 2>&1
) &
SCHEDULER_PID=$!
wait_for scheduler curl -sf "$SCHEDULER/healthz"
CLI="$("$ROOT/devtools/cli.sh")" && cp "$CLI" "$WORK/cactus" || fail "no cactus command line"

log "uploading the sample app"
(cd "$HERE/app" && zip -qr "$WORK/app.zip" .)
RESP="$(curl -sf -H "$AUTHH" -F "platform.cactus.repository.name=smoke-$$" -F "platform.cactus.repository.source=@$WORK/app.zip" "$API/api/v1/repositories/")" || fail "upload rejected"
REPO="$(printf '%s' "$RESP" | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["repository"]["id"])')"
echo "repository $REPO"

json() { python3 -c "import json,sys; d=json.load(sys.stdin)['data']; print($1)"; } # json <python about d>
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
wait_status() { # wait_status <ready|failed>
  STATUS=""
  for i in $(seq 1 180); do
    STATUS="$(curl -sf -H "$AUTHH" "$API/api/v1/repositories/$REPO" | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["status"])' || true)"
    [ "$STATUS" = "$1" ] && return 0
    # a stale failed status from a previous deploy is tolerated for the first seconds
    [ "$1" = ready ] && [ "$STATUS" = failed ] && [ "$i" -gt 5 ] && fail "ingest failed"
    sleep 2
  done
  fail "build did not reach $1 (status: $STATUS)"
}

log "the first deploy is blocked until its secret exists"
wait_status failed
echo "status: failed (secret API_KEY not set yet, the alias did not move)"
[ "$(code "$API/run/$REPO/prod/hello")" != 200 ] || fail "the alias must not move while a secret is missing"

log "setting the secret with cactus env"
printf '%s' "$SECRET_VALUE" | "$WORK/cactus" --api "$API" env set --project "$REPO" --env prod API_KEY >/dev/null || fail "env set"
NAMES="$("$WORK/cactus" --api "$API" env list --project "$REPO" --env prod)"
[ "$NAMES" = "API_KEY" ] || fail "env list must show the name only: $NAMES"
case "$NAMES" in *"$SECRET_VALUE"*) fail "a value leaked into env list" ;; esac

log "redeploying"
curl -sf -H "$AUTHH" -F "platform.cactus.repository.id=$REPO" -F "platform.cactus.repository.source=@$WORK/app.zip" "$API/api/v1/repositories/" >/dev/null || fail "redeploy rejected"
sleep 1
wait_status ready
echo "status: $STATUS"

log "calling the functions"
OUT="$(curl -sf "$API/run/$REPO/prod/hello?name=cactus")" || fail "GET hello failed"
echo "hello -> $OUT"
printf '%s' "$OUT" | grep -q '"hello": *"cactus"' || fail "unexpected hello response"
printf '%s' "$OUT" | grep -q '"greeting": *"bonjour"' || fail "env var from cactus.yaml did not reach the function: $OUT"
printf '%s' "$OUT" | grep -q "\"key_length\": ${#SECRET_VALUE}" || fail "secret from OpenBao did not reach the function: $OUT"

log "rotating the secret"
ROTATED="${SECRET_VALUE}_rotated_longer"
printf '%s' "$ROTATED" | "$WORK/cactus" --api "$API" env set --project "$REPO" --env prod API_KEY >/dev/null || fail "could not rotate the secret"
for _ in $(seq 1 15); do
  sleep 1
  R="$(curl -sf "$API/run/$REPO/prod/hello?name=cactus")" || fail "call after rotation failed"
  printf '%s' "$R" | grep -q "\"key_length\": ${#ROTATED}" && break
done
printf '%s' "$R" | grep -q "\"key_length\": ${#ROTATED}" || fail "rotated secret did not reach new instances: $R"
echo "after rotation -> $R"

OUT="$(curl -sf -X POST -H 'Content-Type: application/json' -d '{"a":1}' "$API/run/$REPO/prod/echo")" || fail "POST echo failed"
echo "echo -> $OUT"

printf '%s' "$OUT" | grep -q '"a": *1' || fail "unexpected echo response"
CODE="$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "$API/run/$REPO/prod/hello")"
[ "$CODE" = 405 ] || fail "expected 405 for DELETE, got $CODE"
CODE="$(curl -s -o /dev/null -w '%{http_code}' "$API/run/$REPO/prod/nope")"
[ "$CODE" = 404 ] || fail "expected 404 for unknown route, got $CODE"

log "live-tail logs"
LOGS="$(curl -sN -H "$AUTHH" --max-time 3 "$API/api/v1/logs?project=$REPO&function=hello&backlog=20" || true)"
printf '%s\n' "$LOGS" | grep -q 'saying hello to cactus' || { printf '%s\n' "$LOGS"; fail "function output did not reach the live-tail stream"; }
printf '%s\n' "$LOGS" | grep -q 'authenticating with \*\*\*' || { printf '%s\n' "$LOGS"; fail "the secret was not redacted in the log stream"; }
if printf '%s' "$LOGS" | grep -q "$SECRET_VALUE"; then fail "SECRET LEAKED into the log stream"; fi
if printf '%s\n' "$LOGS" | grep '^data:' | grep -qv '"invocation":"[^"]'; then fail "a log line is not attributed to an invocation"; fi
printf '%s\n' "$LOGS" | grep '^data:' | head -3

log "a Node.js project"
(cd "$ROOT/sandbox/demo/hello-node" && zip -qr "$WORK/node.zip" . -x 'node_modules/*' .cactus-project)
RESP="$(curl -sf -H "$AUTHH" -F "platform.cactus.repository.name=smoke-node-$$" -F "platform.cactus.repository.source=@$WORK/node.zip" "$API/api/v1/repositories/")" || fail "upload of the Node.js project rejected"
SMOKE_REPO="$REPO"
REPO="$(printf '%s' "$RESP" | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["repository"]["id"])')"
wait_status ready
NODE_RUN="$API/run/$REPO/prod"
REPO="$SMOKE_REPO"
OUT="$(curl -sf "$NODE_RUN/hello?name=node")" || fail "GET hello of the Node.js project failed"
[ "$OUT" = '{"hello":"node"}' ] || fail "unexpected Node.js response: $OUT"
[ "$(code "$NODE_RUN/order/0")" = 404 ] || fail "the status of a Response must reach the client"
[ "$(code -X DELETE "$NODE_RUN/order/7")" = 200 ] || fail "the second route of a function must answer"
[ "$(code "$NODE_RUN/me")" = 401 ] || fail "auth must refuse a call without a key"
[ "$(code -H 'X-Api-Key: demo' "$NODE_RUN/me")" = 401 ] || fail "a parallel check must refuse a call without a user"
OUT="$(curl -sf -H 'X-Api-Key: demo' -H 'X-User: ada' "$NODE_RUN/me")" || fail "GET me failed"
printf '%s' "$OUT" | grep -q '"name":"ada"' || fail "the values of parallel checks must reach the function: $OUT"
OUT="$(curl -sf -X PUT "$NODE_RUN/web/a%20b")" || fail "the raw function failed"
[ "$OUT" = "PUT /a%20b" ] || fail "unexpected raw response: $OUT"
echo "Node.js: input, statuses, routes, auth, middlewares and raw HTTP work"

log "schedules and queues"
RUNS="$("$WORK/cactus" --api "$API" project create "smoke-runs-$$" 2>/dev/null)" || fail "project create"
cp -R "$HERE/runs" "$WORK/runs"
"$WORK/cactus" --api "$API" deploy "$WORK/runs" --project "$RUNS" >"$WORK/runs.out" 2>&1 || { cat "$WORK/runs.out"; fail "deploy of runs"; }
[ "$(code "$API/run/$RUNS/prod/tick")" = 404 ] || fail "a function without a request trigger has no address"
for id in good bad; do curl -sf -X POST -d "{\"id\":\"$id\"}" "$API/run/$RUNS/prod/order" >/dev/null || fail "enqueue $id"; done
run_ended() { # run_ended <function> <state>
  curl -sf -H "$AUTHH" "$API/api/v1/runs/$RUNS?environment=prod&function=$1&state=$2" | python3 -c 'import json,sys; sys.exit(not json.load(sys.stdin)["data"])'
}
for _ in $(seq 1 60); do run_ended send succeeded && break; sleep 1; done
run_ended send succeeded || { tail -20 "$WORK/scheduler.log"; fail "the queue did not start its function"; }
for _ in $(seq 1 80); do run_ended tick succeeded && break; sleep 1; done
run_ended tick succeeded || { tail -20 "$WORK/scheduler.log"; fail "the schedule did not start its function"; }
for _ in $(seq 1 120); do run_ended alert succeeded && break; sleep 1; done # after 3 retries
run_ended send failed && run_ended alert succeeded || { tail -20 "$WORK/scheduler.log"; fail "on_error did not start its function"; }
echo "a queue, a schedule, retries and on_error work"
FLOW="$(curl -sf -X POST -d '{"id":"w"}' "$API/run/$RUNS/prod/approve" | python3 -c 'import json,sys; print(json.load(sys.stdin)["run"])')" || fail "the workflow did not start"
flow() { curl -sf -H "$AUTHH" "$API/api/v1/runs/$RUNS/$FLOW" | python3 -c 'import json,sys; r = json.load(sys.stdin)["data"]; print(r["state"], *[s["name"] + ":" + s["state"] for s in r.get("steps", [])])'; }
for _ in $(seq 1 60); do [ "$(flow)" = "running first:succeeded approval:running" ] && break; sleep 1; done
[ "$(flow)" = "running first:succeeded approval:running" ] || fail "the workflow does not wait: $(flow)"
"$WORK/cactus" --api "$API" runs send "$FLOW" approval --data '{"id":"yes"}' --project "$RUNS" 2>/dev/null || fail "runs send"
for _ in $(seq 1 60); do case "$(flow)" in succeeded*) break ;; esac; sleep 1; done
[ "$(flow)" = "succeeded first:succeeded approval:succeeded second:succeeded" ] || fail "the workflow did not end: $(flow)"
echo "a workflow waits for an event, and goes on"

log "caching, event streams and WebSockets"
RT="$("$WORK/cactus" --api "$API" project create "smoke-realtime-$$" 2>/dev/null)" || fail "project create"
cp -R "$ROOT/sandbox/demo/realtime" "$WORK/realtime"
"$WORK/cactus" --api "$API" deploy "$WORK/realtime" --project "$RT" >"$WORK/realtime.out" 2>&1 || { cat "$WORK/realtime.out"; fail "deploy of realtime"; }
RT_RUN="$API/run/$RT/prod"
FIRST="$(curl -sf "$RT_RUN/now")" || fail "GET now"
[ "$(curl -sf "$RT_RUN/now")" = "$FIRST" ] || fail "the reply was not kept"
curl -sf -o /dev/null -D - "$RT_RUN/now" | grep -qi '^x-cactus-cache: hit' || fail "the reply does not come from the cache"
OUT="$(curl -sfN "$RT_RUN/countdown?from=2")" || fail "GET countdown"
[ "$(printf '%s\n' "$OUT" | grep -c '^data: ')" = 3 ] || fail "unexpected stream: $OUT"
cat >"$WORK/sockets.mjs" <<'EOS'
const base = process.argv[2].replace(/^http/, "ws");
const open = (path) => new Promise((done, failed) => {
  const socket = new WebSocket(base + path);
  const heard = [], waiting = [];
  socket.onmessage = ({ data }) => (waiting.length ? waiting.shift()(data) : heard.push(data));
  socket.onerror = () => failed(new Error("cannot connect to " + path));
  socket.next = () => new Promise((r) => (heard.length ? r(heard.shift()) : waiting.push(r)));
  socket.ended = new Promise((r) => (socket.onclose = (e) => r(e.code)));
  socket.onopen = () => done(socket);
});
const is = (got, want) => { if (got !== want) throw new Error(`got ${got}, want ${want}`); };
setTimeout(() => { console.error("timed out"); process.exit(1); }, 60000).unref();
const [ada, bob] = [await open("/chat?name=ada"), await open("/chat?name=bob")];
is(await ada.next(), "welcome, ada");
is(await bob.next(), "welcome, bob");
ada.send("hi");
is(await bob.next(), "ada: hi"); // sent through the API, from inside a container
is(await ada.next(), "ada: hi");
ada.close();
bob.close();
const game = await open("/guess");
await game.next();
let [low, high, tries] = [1, 100, 0];
for (;;) {
  const n = (low + high) >> 1;
  game.send(String(n));
  tries++;
  const answer = await game.next();
  if (answer.startsWith("yes")) { is(answer, `yes, after ${tries}`); break; }
  if (answer === "higher") low = n + 1; else high = n - 1;
}
is(await game.ended, 1000);
console.log("WebSockets: a chat across connections, and a game in one instance");
EOS
node --use-system-ca "$WORK/sockets.mjs" "$RT_RUN" || fail "WebSockets"
"$WORK/cactus" --api "$API" settings set stream.max_open 0 --project "$RT" >/dev/null || fail "settings set"
[ "$(code "$RT_RUN/countdown")" = 429 ] || fail "a changed setting must apply to the next call"
OUT="$("$WORK/cactus" --api "$API" settings list --project "$RT")" || fail "settings list"
printf '%s\n' "$OUT" | grep 'stream.max_open' | grep -q project || fail "settings list does not say where the value is from: $OUT"
"$WORK/cactus" --api "$API" settings reset stream.max_open --project "$RT" >/dev/null || fail "settings reset"
[ "$(code "$RT_RUN/countdown?from=1")" = 200 ] || fail "the default must be back"
echo "caching, streams, WebSockets and settings work"

log "who may call a function"
T="smoke-tools-$$"; K="smoke-asker-$$"
TID="$("$WORK/cactus" --api "$API" project create "$T" 2>/dev/null)" && KID="$("$WORK/cactus" --api "$API" project create "$K" 2>/dev/null)" || fail "project create"
cp -R "$HERE/access" "$WORK/access"
sed -i.bak "s/ASKER/$K/g" "$WORK/access/tools/app.ts" && sed -i.bak "s/TOOLS/$T/g" "$WORK/access/asker/app.ts" && rm "$WORK"/access/*/*.bak
"$WORK/cactus" --api "$API" deploy "$WORK/access/tools" --project "$TID" >"$WORK/access.out" 2>&1 || { cat "$WORK/access.out"; fail "deploy of tools"; }
"$WORK/cactus" --api "$API" deploy "$WORK/access/asker" --project "$KID" >"$WORK/access.out" 2>&1 || { cat "$WORK/access.out"; fail "deploy of asker"; }
TOOLS="$API/run/$TID/prod"; ASKER="$API/run/$KID/prod"
answer() { # answer <expected> <curl arguments>
  want="$1"; shift
  OUT="$(curl -s "$@")"
  [ "$OUT" = "$want" ] || fail "expected $want, got $OUT ($*)"
}
MISSING="$(curl -s "$TOOLS/nothing")"
answer "$MISSING" -d '{"text":"hello"}' "$TOOLS/listed"
answer "$MISSING" "$TOOLS/listed" # not even that another method exists
answer "$MISSING" "$TOOLS/near"
answer "$MISSING" "$TOOLS/closed" # cactus.yaml overrides the code
answer '{"closed":true}' -H "X-Cactus-Token: $ADMIN" "$TOOLS/closed"
answer '{"closed":true}' -H "$AUTHH" "$TOOLS/closed"
[ "$(code -H "X-Cactus-Token: cact_wrong" "$TOOLS/report")" = 401 ] || fail "an invalid token must be refused"
answer '{"neighbour":{"near":true}}' "$TOOLS/report"
answer '{"ok":{"count":5}}' "$ASKER/ask?name=listed"
answer '{"refused":404}' "$ASKER/ask?name=near"
answer '{"refused":404}' "$ASKER/ask?name=closed"
answer '{"refused":404}' "$ASKER/unscoped"
answer "{\"ok\":\"$K\"}" "$ASKER/read?id=$KID"
answer '{"refused":403}' "$ASKER/read?id=$TID" # in its scopes, but beyond the default limit
answer '{"api":null}' "$ASKER/isolated"
# acting for someone: the rights of both are needed
ONLY="$("$WORK/cactus" --api "$API" token create --name smoke-asker --scopes invoke,deploy --project "$KID" 2>/dev/null)" || fail "token create"
answer '{"refused":404}' -H "X-Cactus-Token: $ONLY" "$ASKER/ask?name=listed"
answer "{\"ok\":\"$K\"}" -H "X-Cactus-Token: $ONLY" "$ASKER/read?id=$KID"
answer '{"refused":403}' -H "X-Cactus-Token: $ADMIN" "$ASKER/read?id=$TID" # not even for an admin
if grep -qE 'cactp_|cact_[A-Za-z0-9_-]{20}' "$WORK/api.log"; then fail "a token or a pass is in the API's log"; fi
echo "visibility, scopes, passes and acting for someone work"

log "calls, traces, X-rays and metrics"
# a project of its own with an environment that is not restricted, as prod is
mkdir "$WORK/lab" && cp "$HERE/app/app.py" "$WORK/lab/"
printf 'version: 1\nproject: lab\nenvironments:\n  dev: { branch: main }\n' >"$WORK/lab/cactus.yaml"
LAB="$("$WORK/cactus" --api "$API" project create "smoke-lab-$$" 2>/dev/null)" || fail "project create"
"$WORK/cactus" --api "$API" deploy "$WORK/lab" --project "$LAB" >"$WORK/lab.out" 2>&1 || { cat "$WORK/lab.out"; fail "deploy of the lab"; }
debug_in() { curl -s -o /dev/null -D - -H "$AUTHH" -H 'X-Cactus-Debug: 1' "$API/run/$1/$2/hello?name=debug"; }
TELEMETRY="$API/api/v1/telemetry"
history() { curl -s -H "$AUTHH" "$TELEMETRY/$1"; }
debug() { debug_in "$LAB" "$1"; }
has() { grep -i "^$1:" >/dev/null; } # reads everything: with -q curl would fail, and pipefail with it
[ "$(code "$API/run/$LAB/dev/hello")" = 200 ] || fail "the lab does not answer"
# everything is off until someone asks: nothing was kept about the calls above
[ "$(history "calls?project=$LAB")" = '{"data":[]}' ] || fail "calls were kept without being asked: $(history "calls?project=$LAB")"
if debug dev | has x-cactus-xray; then fail "debug must be off by default"; fi
for S in "telemetry.calls_keep 1h" "telemetry.logs_keep 1h" "telemetry.traces_sample 100" "telemetry.debug_keep 5m"; do
  # shellcheck disable=SC2086 # a key and a value
  "$WORK/cactus" --api "$API" settings set $S --project "$LAB" >/dev/null || fail "settings set $S"
done
HEADERS="$(debug dev)"
for H in x-cactus-xray x-cactus-trace-id x-cactus-start server-timing; do
  printf '%s' "$HEADERS" | has "$H" || fail "a debug call must have $H: $HEADERS"
done
"$WORK/cactus" --api "$API" settings set telemetry.debug_keep 5m --project "$REPO" >/dev/null || fail "settings set"
if debug_in "$REPO" prod | has x-cactus-xray; then fail "prod is restricted and must refuse debug"; fi
curl -s -o /dev/null -D "$WORK/anonymous" -H 'X-Cactus-Debug: 1' "$API/run/$LAB/dev/hello"
if has x-cactus-xray <"$WORK/anonymous"; then fail "debug needs the right to read logs"; fi
XRAY="$("$WORK/cactus" --api "$API" invoke --project "$LAB" --debug dev 'hello?name=xray' 2>&1)" || fail "cactus invoke --debug: $XRAY"
printf '%s' "$XRAY" | grep -q 'handler' || fail "the X-ray has no steps: $XRAY"
printf '%s\n' "$XRAY"
CALL="$(printf '%s' "$HEADERS" | tr -d '\r' | awk 'tolower($1)=="x-cactus-invocation-id:"{print $2}')"
for _ in $(seq 1 15); do history "calls?project=$LAB&invocation=$CALL" | grep -q "$CALL" && break; sleep 1; done
history "calls?project=$LAB&invocation=$CALL" | grep -q '"function":"hello"' || fail "the call is not in the history"
history "calls?project=$LAB&invocation=$CALL" | grep -q '"memory":[1-9]' || fail "the shim did not tell what the call used"
"$WORK/cactus" --api "$API" settings set telemetry.usage_every 1s >/dev/null || fail "settings set telemetry.usage_every"
for _ in $(seq 1 30); do history "usage?project=$LAB" | grep -q '"cpu_percent"' && break; sleep 1; done
history "usage?project=$LAB" | grep -q '"cpu_percent"' || fail "no usage of the instances: $(history "usage?project=$LAB")"
"$WORK/cactus" --api "$API" settings reset telemetry.usage_every >/dev/null
"$WORK/cactus" --api "$API" logs --project "$LAB" --since 1h | grep 'saying hello' >/dev/null || fail "no past logs"
history "traces/$CALL" | grep -q '"name":"handler"' || fail "the trace has no handler: $(history "traces/$CALL")"
history "stats?project=$LAB" | grep -q '"function":"hello"' || fail "no sums: $(history "stats?project=$LAB")"
[ "$(code "$TELEMETRY/calls?project=$LAB")" = 401 ] || fail "the history needs a token"
if curl -sf "$HISTORY/" -H 'X-ClickHouse-User: smoke' -H 'X-ClickHouse-Key: smoke' --data-binary "SELECT * FROM cactus.calls FORMAT JSONEachRow" | grep 'name=debug' >/dev/null; then fail "a query string was stored"; fi
portless alias metrics.cactus-smoke 19090 --force >/dev/null
curl -sf "$METRICS/metrics" | grep 'cactus_calls_total{.*function="hello"' >/dev/null || fail "no metrics"
echo "telemetry: off by default; then calls, traces, sums, X-rays and metrics; refused in prod and without a token"

log "users, groups, roles and limits"
cact() { "$WORK/cactus" --api "$API" "$@"; }
cact user create ada >/dev/null && cact group create readers && cact group add readers ada || fail "user or group"
ADA="$(cact user token ada --name smoke 2>/dev/null)" || fail "personal token"
as_ada() { "$WORK/cactus" --api "$API" --token "$ADA" "$@"; }
if as_ada project list >/dev/null 2>&1; then fail "a new user has no rights"; fi
cact role give --group readers viewer "$T" >/dev/null || fail "role give"
[ "$(as_ada project list | awk '{print $2}')" = "$T" ] || fail "ada must see one project only: $(as_ada project list)"
as_ada me | grep -q "viewer on $T/\*/\*, group readers" || fail "me: $(as_ada me)"
answer "$MISSING" -H "X-Cactus-Token: $ADA" "$TOOLS/closed"
READ_AS_ADA=(-H "X-Cactus-Token: $ADA" "$ASKER/read?id=$TID")
answer '{"refused":403}' "${READ_AS_ADA[@]}" # beyond the limit of the project
cact limit set "$K" 'cactus.role.viewer@*' >/dev/null || fail "limit set"
answer "{\"ok\":\"$T\"}" "${READ_AS_ADA[@]}"
answer '{"refused":403}' -H "X-Cactus-Token: $ADA" "$ASKER/read?id=$KID" # the function may, ada may not
cact access check --user ada --as "$K/prod/read" project.get "$T" | grep -q '^allowed' || fail "access check"
cact access check --user ada project.delete "$T" | grep -q "^refused: ada has no right" || fail "access check of a refusal"
FNS="$(curl -s -H "Authorization: Bearer $ADA" "$API/api/v1/functions?attribute=smoke.v1.tool")"
printf '%s' "$FNS" | python3 -c 'import json,sys; f, = json.load(sys.stdin)["data"]; assert f["name"] == "listed" and f["args"][0]["name"] == "text", f' || fail "functions by attribute: $FNS"
curl -s -H "$AUTHH" "$API/api/v1/logs/lines?project=$TID&environment=dev" | grep -q '"data":\[\]' || fail "logs of an environment without calls"
cact role give --user ada creator >/dev/null || fail "platform role"
OWNED="$(as_ada project create "smoke-owned-$$" 2>/dev/null)" && as_ada project delete "$OWNED" --yes >/dev/null || fail "the creator owns a project"
if as_ada project delete "$T" --yes >/dev/null 2>&1; then fail "a viewer deleted a project"; fi
cact user disable ada >/dev/null
[ "$(code -H "Authorization: Bearer $ADA" "$API/api/v1/me")" = 401 ] || fail "a disabled user must be refused at once"
echo "rights follow users, groups, roles and limits, and stop at once"

log "git webhooks"
# A fake GitHub API serves the "commit": the sample app with a changed function.
GIT_SRC="$WORK/git-src/acme-smoke-0123456789abcdef"
mkdir -p "$GIT_SRC" && cp -R "$HERE/app/." "$GIT_SRC/"
sed -i.bak -e 's/"hello": name/"hello_from_git": name/' -e 's/"greeting": /"feature": os.environ.get("FEATURE_X", "unset"), "greeting": /' "$GIT_SRC/app.py" && rm "$GIT_SRC/app.py.bak"
# the commit also reads a GitHub variable of the bound repository (connector github)
sed -i.bak 's/^    GREETING: bonjour$/    GREETING: bonjour\n    FEATURE_X: { from: gh, name: FEATURE_X }/' "$GIT_SRC/cactus.yaml" && rm "$GIT_SRC/cactus.yaml.bak"
printf 'env_connectors:\n  gh: { type: github }\n' >>"$GIT_SRC/cactus.yaml"
(cd "$WORK/git-src" && zip -qr "$WORK/commit.zip" .)
cat >"$WORK/fakegithub.py" <<PY
import http.server, os, sys
data = open(sys.argv[1], "rb").read()
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        with open(sys.argv[2], "ab") as f:
            f.write(self.path.encode() + b" " + self.headers.get("Authorization", "").encode() + b" " + body + b"\\n")
        self.send_response(201); self.end_headers()
    def do_GET(self):
        if "/environments/prod/variables/FEATURE_X" in self.path:
            ok = self.headers.get("Authorization") == "Bearer ghp_smoke"
            self.send_response(200 if ok else 403); self.end_headers()
            if ok: self.wfile.write(b'{"name":"FEATURE_X","value":"flag-on","updated_at":"2026-01-01T00:00:00Z"}')
            return
        self.send_response(200 if "/zipball/" in self.path else 404); self.end_headers()
        if "/zipball/" in self.path: self.wfile.write(data)
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()
PY
portless github.cactus-smoke python3 "$WORK/fakegithub.py" "$WORK/commit.zip" "$WORK/statuses.log" >"$WORK/github.log" 2>&1 & GH_PID=$!
wait_for "fake github" curl -sf -o /dev/null "$GITHUB/zipball/ready" # -f: portless itself answers 404 before the app registers
curl -sf -H "$AUTHH" -X PUT -d '{"provider":"github","owner":"acme","name":"smoke"}' "$API/api/v1/bindings/$REPO" >/dev/null || fail "binding rejected"
HOOK_SECRET="whsec_$$"
curl -sf -H "X-Vault-Token: smoke" -X POST -d '{"data":{"value":"ghp_smoke"}}' "$BAO/v1/secret/data/$REPO/sync/token" >/dev/null || fail "could not store the repository token"
curl -sf -H "X-Vault-Token: smoke" -X POST -d "{\"data\":{\"value\":\"$HOOK_SECRET\"}}" "$BAO/v1/secret/data/$REPO/sync/webhook-secret" >/dev/null || fail "could not store the webhook secret"
PUSH='{"ref":"refs/heads/main","after":"0123456789abcdef","repository":{"full_name":"acme/smoke"}}'
SIG="sha256=$(printf '%s' "$PUSH" | openssl dgst -sha256 -hmac "$HOOK_SECRET" | awk '{print $NF}')"
hook() { curl -s -o /dev/null -w '%{http_code}' -X POST -H "X-GitHub-Event: push" -H "X-GitHub-Delivery: $1" -H "X-Hub-Signature-256: $2" -d "$PUSH" "$API/api/v1/hooks/github"; }
[ "$(hook d-1 "$SIG")" = 202 ] || fail "signed push was not accepted"
[ "$(hook d-1 "$SIG")" = 200 ] || fail "the redelivery was not recognized as a duplicate"
[ "$(hook d-2 sha256=00)" = 401 ] || fail "a forged push was not rejected"
echo "signed push accepted, redelivery deduplicated, forgery rejected"

GITOUT=""
for _ in $(seq 1 90); do
  GITOUT="$(curl -s "$API/run/$REPO/prod/hello?name=cactus" || true)"
  printf '%s' "$GITOUT" | grep -q hello_from_git && break
  sleep 2
done
printf '%s' "$GITOUT" | grep -q hello_from_git || fail "the pushed commit was not deployed: $GITOUT"
printf '%s' "$GITOUT" | grep -q '"feature": "flag-on"' || fail "the GitHub variable did not reach the function: $GITOUT"
echo "git push deployed -> $GITOUT"
for _ in $(seq 1 20); do grep -q '"state":"success"' "$WORK/statuses.log" 2>/dev/null && break; sleep 1; done
grep -q '/repos/acme/smoke/statuses/0123456789abcdef Bearer ghp_smoke .*"context":"cactus/prod".*"state":"pending"' "$WORK/statuses.log" || fail "no pending commit status: $(cat "$WORK/statuses.log" 2>/dev/null)"
grep -q '"state":"success"' "$WORK/statuses.log" || fail "no success commit status"
echo "commit statuses: pending, then success"

log "pull request preview"
PR_BODY() { printf '{"action":"%s","number":142,"repository":{"full_name":"acme/smoke"},"pull_request":{"number":142,"draft":false,"merged":false,"user":{"login":"qe"},"head":{"sha":"fedcba9876543210","repo":{"full_name":"acme/smoke"}},"base":{"ref":"main","repo":{"full_name":"acme/smoke"}}}}' "$1"; }
pr_hook() { local b; b="$(PR_BODY "$1")"; curl -s -o /dev/null -w '%{http_code}' -X POST -H "X-GitHub-Event: pull_request" -H "X-GitHub-Delivery: $2" -H "X-Hub-Signature-256: sha256=$(printf '%s' "$b" | openssl dgst -sha256 -hmac "$HOOK_SECRET" | awk '{print $NF}')" -d "$b" "$API/api/v1/hooks/github"; }
PREVIEW="acme/smoke-$$/142"
[ "$(pr_hook opened d-pr1)" = 202 ] || fail "the pull request was not accepted"
for _ in $(seq 1 60); do grep -q "now served by preview \"$PREVIEW\"" "$WORK/api.log" && break; sleep 2; done
grep -q "now served by preview \"$PREVIEW\"" "$WORK/api.log" || fail "the preview was not deployed"
PREVIEW_OUT="$(curl -s "$API/run/$REPO/preview/acme/smoke-$$/142/hello?name=preview")"
printf '%s' "$PREVIEW_OUT" | grep -q '"hello_from_git": "preview"' || fail "the preview did not answer: $PREVIEW_OUT"
echo "preview answers -> $PREVIEW_OUT"
[ "$(pr_hook closed d-pr2)" = 202 ] || fail "closing the pull request was not accepted"
for _ in $(seq 1 20); do grep -q "preview \"$PREVIEW\" torn down" "$WORK/api.log" && break; sleep 1; done
grep -q "preview \"$PREVIEW\" torn down" "$WORK/api.log" || fail "the preview was not torn down"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$API/run/$REPO/preview/acme/smoke-$$/142/hello")" = 404 ] || fail "the torn down preview still answers"
echo "preview $PREVIEW deployed, answered, then torn down"
grep -q "projectsync: project $REPO: branch \"main\" at 01234567 -> deploy \"prod\"" "$WORK/api.log" || fail "the policy did not decide a deploy of prod"


log "retiring an environment"
OUT="$("$WORK/cactus" --api "$API" env retire --project "$REPO" --env prod)" || fail "env retire"
[ "$(code "$API/run/$REPO/prod/hello")" = 404 ] || fail "a retired environment must stop answering"
"$WORK/cactus" --api "$API" env list --project "$REPO" --env prod | grep -q API_KEY || fail "retiring must keep secrets by default"
curl -sf -H "$AUTHH" -F "platform.cactus.repository.id=$REPO" -F "platform.cactus.repository.source=@$WORK/app.zip" "$API/api/v1/repositories/" >/dev/null || fail "redeploy after retirement"
for _ in $(seq 1 60); do [ "$(code "$API/run/$REPO/prod/hello")" = 200 ] && break; sleep 2; done
[ "$(code "$API/run/$REPO/prod/hello")" = 200 ] || fail "redeploying must bring the environment back"
echo "retirement: environment stopped answering, secrets kept, redeploy brought it back"

log "authentication"
[ "$(code "$API/api/v1/repositories/")" = 401 ] || fail "listing projects without a token must be 401"
[ "$(code "$API/api/v1/repositories/$REPO")" = 401 ] || fail "reading a project without a token must be 401"
[ "$(code -m 3 "$API/api/v1/logs?project=$REPO")" = 401 ] || fail "reading logs without a token must be 401"
[ "$(code -H "Authorization: Bearer cact_forged" "$API/api/v1/repositories/")" = 401 ] || fail "a forged token must be 401"
[ "$(code "$API/healthz")" = 200 ] || fail "healthz stays open"
[ "$(code "$API/run/$REPO/prod/hello")" = 200 ] || fail "function endpoints stay open"
CT="$("$WORK/cactus" --api "$API" token create --name smoke-ci --scopes deploy,logs --project "$REPO" 2>/dev/null)" || fail "token create"
case "$CT" in cact_*) ;; *) fail "unexpected token: $CT" ;; esac
CTH="Authorization: Bearer $CT"
[ "$(code -H "$CTH" "$API/api/v1/repositories/$REPO")" = 200 ] || fail "a project token must read its project"
[ "$(code -H "$CTH" "$API/api/v1/repositories/")" = 403 ] || fail "a project token must not list every project"
[ "$(code -H "$CTH" "$API/api/v1/repositories/$(uuidgen | tr A-Z a-z)")" = 403 ] || fail "a project token must not read another project"
[ "$(code -H "$CTH" "$API/api/v1/tokens/")" = 403 ] || fail "a project token must not manage tokens"
[ "$(code -H "$CTH" -m 3 "$API/api/v1/logs")" = 403 ] || fail "a project token must name its project for logs"
[ "$(code -H "$CTH" -m 3 "$API/api/v1/logs?project=$REPO")" = 200 ] || fail "a project token reads its logs"
TID="$("$WORK/cactus" --api "$API" token list | awk '/smoke-ci/ {print $1}')"
"$WORK/cactus" --api "$API" token revoke "$TID" >/dev/null || fail "token revoke"
[ "$(code -H "$CTH" "$API/api/v1/repositories/$REPO")" = 401 ] || fail "a revoked token must stop working"
echo "authentication: open without token refused, project token confined, revocation effective"

log "the cactus command line"
CACTUS="$WORK/cactus --api $API"
cp -R "$HERE/app" "$WORK/cli-app"
"$WORK/cactus" --api "$API" status --project "$REPO" | grep -q ready || fail "cactus status"
OUT="$($CACTUS invoke --project "$REPO" prod "hello?name=cli" 2>/dev/null)" || fail "cactus invoke failed"
printf '%s' "$OUT" | grep -q '"hello": "cli"' || fail "cactus invoke returned: $OUT"
LOGOUT="$($CACTUS logs --project "$REPO" --function hello -n 20)" || fail "cactus logs failed"
printf '%s\n' "$LOGOUT" | grep -q 'saying hello to cli' || fail "cactus logs did not show the function output: $LOGOUT"
printf '%s\n' "$LOGOUT" | grep -q 'authenticating with \*\*\*' || fail "cactus logs must show redacted secrets"
if printf '%s' "$LOGOUT" | grep -q "$SECRET_VALUE"; then fail "SECRET LEAKED through cactus logs"; fi
# a new revision of the same project, uploaded as a zip, built and deployed to prod
(cd "$WORK/cli-app" && $CACTUS deploy . --project "$REPO") >"$WORK/deploy.out" 2>&1 || { cat "$WORK/deploy.out"; fail "cactus deploy failed"; }
grep -q 'status: ready' "$WORK/deploy.out" || { cat "$WORK/deploy.out"; fail "cactus deploy did not reach ready"; }
OUT="$($CACTUS invoke --project "$REPO" prod "hello?name=zip" 2>/dev/null)"
printf '%s' "$OUT" | grep -q '"hello": "zip"' || fail "the zip revision is not serving: $OUT"
echo "cactus: status, invoke, logs and deploy work -> $OUT"

log "project lifecycle"
PNAME="smoke-life-$$"
PID_="$($CACTUS project create "$PNAME" 2>/dev/null)" || fail "project create"
$CACTUS project list | grep -q "$PID_.*$PNAME.*empty" || fail "a new project must be listed as empty: $($CACTUS project list)"
[ "$(code -H "$AUTHH" -H 'Content-Type: application/json' -d "{\"name\":\"$PNAME\"}" "$API/api/v1/repositories/")" = 409 ] || fail "a duplicate name must be 409"
# an empty project can be given its secret first, so the first deploy succeeds
printf 'life-secret' | $CACTUS env set --project "$PID_" --env prod API_KEY >/dev/null || fail "env set on an empty project"
cp -R "$HERE/app" "$WORK/life-app"
$CACTUS deploy "$WORK/life-app" --project "$PID_" >"$WORK/life.out" 2>&1 || { cat "$WORK/life.out"; fail "deploy to a created project"; }
LISTED="$($CACTUS list --project "$PID_")" || fail "cactus list"
echo "$LISTED"
printf '%s\n' "$LISTED" | grep -q 'prod .*hello .*GET /hello' || fail "cactus list must show the routes of prod"
$CACTUS project edit "$PNAME" --name "$PNAME-renamed" >/dev/null || fail "project edit"
[ "$(code "$API/run/$PID_/prod/hello")" = 200 ] || fail "a renamed project must keep serving"
LT="$($CACTUS token create --name smoke-life --scopes deploy --project "$PID_" 2>/dev/null)" || fail "token create"
[ "$(code -X DELETE -H "Authorization: Bearer $LT" "$API/api/v1/repositories/$PID_")" = 403 ] || fail "deleting needs an admin token"
echo "wrong" | $CACTUS project delete "$PID_" >/dev/null 2>&1 && fail "a wrong confirmation must not delete"
[ "$(code "$API/run/$PID_/prod/hello")" = 200 ] || fail "the project must survive a wrong confirmation"
echo "$PNAME-renamed" | $CACTUS project delete "$PID_" 2>/dev/null || fail "project delete"
[ "$(code "$API/run/$PID_/prod/hello")" = 404 ] || fail "a deleted project must stop answering"
[ "$(code -H "$AUTHH" "$API/api/v1/repositories/$PID_")" = 404 ] || fail "a deleted project must be gone"
[ "$(code -H "Authorization: Bearer $LT" "$API/api/v1/repositories/$PID_")" = 401 ] || fail "its tokens must be revoked"
[ "$(code -H 'X-Vault-Token: smoke' "$BAO/v1/secret/metadata/$PID_?list=true")" = 404 ] || fail "its secrets must be gone"
sql() { compose exec -T postgres psql -U smoke -d platform.cmaestro -tAc "$1" | tr -d '[:space:]'; }
LEFT="$(sql "select (select count(*) from repositories where id='$PID_') + (select count(*) from artifacts where repository_id='$PID_') + (select count(*) from changes where project_id='$PID_') + (select count(*) from catalog_functions where project_id='$PID_') + (select count(*) from catalog_releases where project_id='$PID_') + (select count(*) from catalog_aliases where project_id='$PID_') + (select count(*) from function_builds where repository like '%/$PID_/%')")"
[ "$LEFT" = 0 ] || fail "records left after deletion: $LEFT"
[ "$(sql "select count(*) from catalog_aliases where project_id='$REPO'")" != 0 ] || fail "another project must be untouched"
KEYS="$(for B in $(curl -sf "$S3/" | grep -o '<Name>[^<]*' | sed 's/<Name>//'); do curl -sf "$S3/$B?list-type=2" | grep -o '<Key>[^<]*'; done || true)"
# the other project's archives prove that the listing sees archives at all
printf '%s' "$KEYS" | grep -q "$REPO" || fail "could not list the archives: $KEYS"
if printf '%s' "$KEYS" | grep -q "$PID_"; then fail "archives left after deletion: $KEYS"; fi
echo "project: create, configure, deploy, list, rename and delete work; nothing left behind"

log "deployments, stages and rollback"
STAGED="$(curl -sf -H "$AUTHH" -H 'Content-Type: application/json' -d "{\"name\":\"smoke-stages-$$\"}" "$API/api/v1/repositories/" | json "d['repository']['id']")" || fail "create the staged project"
REPOS="$API/api/v1/repositories"
mkdir "$WORK/staged"
version() { # version <name>: writes the code
  printf 'version: 1\nenvironments: { dev: {}, prod: {} }\nstages: [dev, prod]\nenv: { prod: { KEY: { secret: true } } }\n' >"$WORK/staged/cactus.yaml"
  printf 'from cactuskit import ApiMethod, cactuize\n\n@cactuize(method=ApiMethod.GET)\ndef hello():\n    return {"version": "%s"}\n' "$1" >"$WORK/staged/app.py"
  (cd "$WORK/staged" && rm -f ../staged.zip && zip -qr ../staged.zip .)
}
deployment() { curl -sf -H "$AUTHH" "$REPOS/$STAGED/deployments/$1"; }
staged() { # staged <environment> <commit>: uploads, waits, and prints the id of the deployment
  local id status
  id="$(curl -sf -H "$AUTHH" -F "platform.cactus.repository.id=$STAGED" -F "platform.cactus.repository.source=@$WORK/staged.zip" \
    -F "platform.cactus.deployment.environment=$1" -F "platform.cactus.deployment.commit=$2" "$REPOS/" | json "d['deployment']")" || return 1
  for _ in $(seq 1 90); do
    status="$(deployment "$id" | json "d['status']")"
    [ "$status" = building ] || break
    sleep 2
  done
  echo "$id"
}
serves() { curl -s "$API/run/$STAGED/$1/hello"; }
post() { curl -s -X POST -H "$AUTHH" -d "$2" "$REPOS/$STAGED/environments/$1"; }
ONE="$(printf 'a%.0s' $(seq 40))"; TWO="$(printf 'b%.0s' $(seq 40))"
version one; FIRST="$(staged dev "$ONE")" || fail "deploying to dev"
serves dev | grep -q one || fail "dev does not serve: $(deployment "$FIRST")"
[ "$(code "$API/run/$STAGED/prod/hello")" = 404 ] || fail "deploying to dev must not touch prod"
post prod/promote "{\"from\":\"dev\",\"deployment\":\"$FIRST\"}" | grep -q variables_missing || fail "prod needs KEY"
curl -sf -X PUT -H "$AUTHH" -d '{"value":"v"}' "$API/api/v1/env/$STAGED/prod/KEY" >/dev/null || fail "set KEY"
post prod/promote "{\"from\":\"dev\",\"deployment\":\"$FIRST\"}" | grep -q "\"commit\":\"$ONE\"" || fail "promote"
serves prod | grep -q one || fail "prod must serve what dev served"
version two; SECOND="$(staged dev "$TWO")" || fail "deploying again"
post prod/promote "{\"from\":\"dev\",\"deployment\":\"$FIRST\"}" | grep -q source_changed || fail "dev has changed since"
serves prod | grep -q one || fail "a refused promotion must change nothing"
post prod/promote "{\"from\":\"dev\",\"deployment\":\"$SECOND\"}" >/dev/null
serves prod | grep -q two || fail "the second promotion"
post prod/rollback '' | grep -q "\"commit\":\"$ONE\"" || fail "rollback"
serves prod | grep -q one || fail "prod must serve the first version again"
curl -sf -H "$AUTHH" "$REPOS/$STAGED/environments/prod" | grep -q "\"commit\":\"$ONE\"" || fail "prod must tell its commit"
printf 'no-such-package-of-cactus==9.9.9\n' >"$WORK/staged/requirements.txt"
version three; BROKEN="$(deployment "$(staged dev "$TWO")")"
[ "$(printf '%s' "$BROKEN" | json "d['status']")" = failed ] || fail "a build that cannot work: $BROKEN"
printf '%s' "$BROKEN" | json "d['output']" | grep -q no-such-package-of-cactus || fail "the output of the build is lost: $BROKEN"
rm "$WORK/staged/requirements.txt"
staged nowhere "$TWO" >/dev/null
curl -sf -H "$AUTHH" "$REPOS/$STAGED/deployments?limit=1" | grep -q 'nowhere' || fail "an environment that is not declared must be named"
STACK="$(curl -sf -H "$AUTHH" "$API/api/v1/stack")" || fail "stack"
printf '%s' "$STACK" | json "','.join(s['name'] for s in d['services'] if s['state'] != 'ok')" | grep -qx '' || fail "a service does not work: $STACK"
if printf '%s' "$STACK" | grep -q 'localhost\|127.0.0.1'; then fail "the stack names an address: $STACK"; fi
curl -sf -X DELETE -H "$AUTHH" "$REPOS/$STAGED" >/dev/null || fail "delete the staged project"
echo "deployments: to dev, promoted, rolled back; failures keep their reason; every service answers"

log "api docs"
curl -sf "$API/openapi.json" | grep -q '"securitySchemes":{"apiToken"' || fail "the docs must offer a token input"
echo "openapi.json declares the API token"

log "invocation log"
grep '^.*invoke ' "$WORK/api.log" | tail -5 || true
echo
echo "SMOKE OK"
