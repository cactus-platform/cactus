package python

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// kitPath finds the cactuskit sources: $CACTUSKIT_PYTHON, or a checkout next to
// this repository. Tests that need the library are skipped without it.
func kitPath(t *testing.T) string {
	t.Helper()
	candidates := []string{os.Getenv("CACTUSKIT_PYTHON")}
	for _, up := range []string{"../../../../cactuskit/python", "../../../../cactuskit"} {
		candidates = append(candidates, up)
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(c, "cactuskit", "runtime.py")); err == nil {
			abs, err := filepath.Abs(c)
			if err != nil {
				t.Fatal(err)
			}
			return abs
		}
	}
	t.Skip("cactuskit 0.4 not found; set CACTUSKIT_PYTHON")
	return ""
}

const chainModule = `
import asyncio, dataclasses, threading, time
from cactuskit import (CactusResponse, Request, Response, cactuize, cactuize_controller, context, parallel)

def a(request, next):
    print("a in"); r = next(request); print("a out"); return r

def b(request, next):
    print("b in"); r = next(request); print("b out"); return r

@cactuize(middlewares=[a, b])
def ordered(x: int):
    print("handler"); return {"x": x}

def guard(request, next):
    if request.headers.get("x-key") != "k":
        return Response({"error": "no key"}, status=403)
    return next(request)

@cactuize(middlewares=[guard])
def guarded():
    print("handler ran"); return {"ok": True}

def rewrite(request, next):
    return next(dataclasses.replace(request, body=b'{"x": 42}'))

@cactuize(middlewares=[rewrite])
def rewritten(x: int):
    return {"x": x}

def forgetful(request, next):
    next(request)

@cactuize(middlewares=[forgetful])
def forgot():
    return {}

def broken(request, next):
    raise ValueError("secret detail")

@cactuize(middlewares=[broken])
def breaks():
    print("handler ran"); return {}

def slow_user(request):
    time.sleep(0.3); return {"name": "ada"}

def slow_quota(request):
    time.sleep(0.3); return 7

@cactuize(middlewares=[parallel(slow_user, slow_quota)])
def together():
    return {"user": context().state["slow_user"], "quota": context().state["slow_quota"]}

def late_refusal(request):
    time.sleep(0.2); return Response({"by": "late"}, status=401)

def quick_refusal(request):
    return Response({"by": "quick"}, status=429)

@cactuize(middlewares=[parallel(late_refusal, quick_refusal)])
def refused():
    print("handler ran"); return {}

def failing(request):
    raise ValueError("secret detail")

@cactuize(middlewares=[parallel(slow_quota, failing)])
def failed_check():
    print("handler ran"); return {}

@cactuize()
async def plain_async(x: int):
    await asyncio.sleep(0); return {"x": x, "loop": id(asyncio.get_running_loop())}

async def async_user(request):
    await asyncio.sleep(0.3); return "ada"

async def async_wrap(request, next):
    r = await next(request); print("wrapped"); return r

@cactuize(middlewares=[async_wrap, parallel(async_user, slow_quota)])
async def async_all(request: Request):
    return Response(f"{request.state['async_user']} {request.state['slow_quota']} {request.method}")

@cactuize(middlewares=[async_wrap])
def async_around_sync():
    return {"ok": True}

@cactuize(middlewares=[a])
async def bad_mix():
    return {}

@cactuize(auth=lambda request: request.headers.get("x-key") == "k", middlewares=[a])
def private():
    print("handler ran"); return {"ok": True}

@cactuize(middlewares=["a"])
def by_name():
    return {"ok": True}

@cactuize(middlewares=["nope"])
def bad_name():
    return {}

@cactuize_controller(middlewares=[a])
class Orders:
    @cactuize(middlewares=[b])
    def get(self, id: str):
        return {"id": id}

async def plain():
    return {"plain": True}
`

type shimRun struct {
	Ready   bool
	Results []map[string]any
	Logs    string
	Took    time.Duration
}

func runShim(t *testing.T, pythonPath, target string, events ...string) shimRun {
	t.Helper()
	return runModule(t, chainModule, pythonPath, target, events...)
}

func runModule(t *testing.T, module, pythonPath, target string, events ...string) shimRun {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shim.py"), shim, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "shim.py")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CACTUS_TARGET=app:"+target, "PYTHONDONTWRITEBYTECODE=1",
		"PYTHONPATH="+dir+string(os.PathListSeparator)+pythonPath)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	var logs strings.Builder
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var run shimRun
	sc := bufio.NewScanner(out)
	run.Ready = sc.Scan()
	start := time.Now()
	for _, e := range events {
		if _, err := io.WriteString(in, e+"\n"); err != nil || !sc.Scan() {
			break
		}
		var res map[string]any
		if err := json.Unmarshal(sc.Bytes(), &res); err != nil {
			t.Fatalf("bad line %q", sc.Text())
		}
		run.Results = append(run.Results, res)
	}
	run.Took = time.Since(start)
	in.Close()
	_ = cmd.Wait()
	run.Logs = logs.String()
	return run
}

func TestChain(t *testing.T) {
	kit := kitPath(t)
	const get = `{"id":"1","payload":{},"http":{"method":"GET","path":"/"}}`
	const withKey = `{"id":"1","payload":{},"headers":{"x-key":"k"}}`
	cases := []struct {
		target, event string
		status        float64
		payload       string // JSON, "" to skip
		logs          []string
		notLogs       string
	}{
		{"ordered", `{"id":"1","payload":{"x":5}}`, 200, `{"x":5}`, []string{"a in\nb in\nhandler\nb out\na out\n"}, ""},
		{"guarded", get, 403, "", nil, "handler ran"},
		{"guarded", withKey, 200, `{"ok":true}`, nil, ""},
		{"rewritten", `{"id":"1","payload":{"x":5}}`, 200, `{"x":42}`, nil, ""},
		{"forgot", get, 500, "", []string{"returned nothing"}, ""},
		{"breaks", get, 500, "", nil, "handler ran"},
		{"together", get, 200, `{"quota":7,"user":{"name":"ada"}}`, nil, ""},
		{"refused", get, 401, "", nil, "handler ran"},
		{"failed_check", get, 500, "", nil, "handler ran"},
		{"async_around_sync", get, 200, `{"ok":true}`, []string{"wrapped"}, ""},
		{"private", get, 401, `{"error":"authentication required"}`, nil, "a in"}, // auth comes before middlewares
		{"private", withKey, 200, `{"ok":true}`, []string{"handler ran"}, ""},
		{"by_name", get, 200, `{"ok":true}`, []string{"a in"}, ""},
		{"Orders.get", `{"id":"1","payload":{"id":"no"},"params":{"id":"7"}}`, 200, `{"id":"7"}`, []string{"a in\nb in\nb out\na out\n"}, ""},
		{"plain", get, 200, `{"plain":true}`, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.target, func(t *testing.T) {
			run := runShim(t, kit, c.target, c.event)
			if len(run.Results) != 1 {
				t.Fatalf("no result; logs:\n%s", run.Logs)
			}
			res := run.Results[0]
			if res["status"] != c.status {
				t.Fatalf("status %v, want %v: %v\n%s", res["status"], c.status, res, run.Logs)
			}
			if c.payload != "" && sprint(res["payload"]) != c.payload {
				t.Fatalf("payload %s, want %s", sprint(res["payload"]), c.payload)
			}
			for _, want := range c.logs {
				if !strings.Contains(run.Logs, want) {
					t.Errorf("logs miss %q:\n%s", want, run.Logs)
				}
			}
			if c.notLogs != "" && strings.Contains(run.Logs, c.notLogs) {
				t.Errorf("logs must not have %q:\n%s", c.notLogs, run.Logs)
			}
			if strings.Contains(sprint(res), "secret detail") {
				t.Errorf("error leaked: %v", res)
			}
		})
	}
}

const classModule = `
from cactuskit import cactuize

def has_key(request):
    return request.headers.get("x-key") == "k"

@cactuize(prefix="admin", auth=has_key)
class Admin:
    @cactuize()
    def inherits(self):
        print("handler ran"); return {"ok": True}

    @cactuize(auth=lambda: True)
    def own(self):
        return {"ok": True}
`

// The check of a class runs for the methods that have none.
func TestAuthOfClass(t *testing.T) {
	kit := kitPath(t)
	if b, err := os.ReadFile(filepath.Join(kit, "cactuskit", "declare.py")); err != nil || !strings.Contains(string(b), "_cactus_auth") {
		t.Skip("needs a cactuskit whose classes have an auth")
	}
	const get = `{"id":"1","payload":{}}`
	run := runModule(t, classModule, kit, "Admin.inherits", get, `{"id":"2","payload":{},"headers":{"x-key":"k"}}`)
	if len(run.Results) != 2 || run.Results[0]["status"] != 401.0 || run.Results[1]["status"] != 200.0 {
		t.Fatalf("%+v", run)
	}
	if n := strings.Count(run.Logs, "handler ran"); n != 1 {
		t.Errorf("the handler ran %d times", n)
	}
	if run := runModule(t, classModule, kit, "Admin.own", get); len(run.Results) != 1 || run.Results[0]["status"] != 200.0 {
		t.Errorf("its own check wins: %+v", run)
	}
}

const runsModule = `
from cactuskit import cactuize, cron, current_run, queue

@cactuize(prefix="jobs", auth=lambda: False)
class Jobs:
    @cactuize(triggers=[queue("mail")])
    async def send(self, to: str, copy: str = ""):
        run = current_run()
        return {"to": to, "run": run and [run.id, run.attempt, run.queue]}

    @cactuize(triggers=[cron("@daily")])
    def clean(self):
        yield "a"
        yield current_run().scheduled_at.hour
`

// A Run is no request: its function is called without the check of the class.
func TestRuns(t *testing.T) {
	kit := kitPath(t)
	if _, err := os.Stat(filepath.Join(kit, "cactuskit", "runs.py")); err != nil {
		t.Skip("needs a cactuskit with Runs")
	}
	run := runModule(t, runsModule, kit, "Jobs.send",
		`{"id":"1","entry":"queue","payload":{"to":"ada","other":1},"run":{"id":"r1","attempt":2,"queue":"mail"}}`,
		`{"id":"2","entry":"queue","payload":{}}`,
		`{"id":"3","entry":"http","payload":{"to":"ada"}}`)
	if len(run.Results) != 3 || sprint(run.Results[0]["payload"]) != `{"run":["r1",2,"mail"],"to":"ada"}` {
		t.Fatalf("%+v", run)
	}
	if run.Results[1]["status"] != 400.0 || run.Results[2]["status"] != 401.0 {
		t.Errorf("a missing argument, and a request that the check refuses: %+v", run.Results)
	}
	run = runModule(t, runsModule, kit, "Jobs.clean", `{"id":"1","entry":"cron","payload":{},"run":{"id":"r1","attempt":1,"scheduled_at":"2026-06-01T03:00:00Z"}}`)
	if len(run.Results) != 1 || run.Results[0]["status"] != 200.0 {
		t.Fatalf("%+v", run)
	}
}

func TestParallelOverlapsAndRefusalIsStable(t *testing.T) {
	kit := kitPath(t)
	const get = `{"id":"1","payload":{}}`
	if run := runShim(t, kit, "together", get); run.Took > 550*time.Millisecond {
		t.Errorf("two 300ms checks took %s, they must overlap", run.Took)
	}
	// The slow refusal is first in the list, so it answers although the other is quicker.
	run := runShim(t, kit, "refused", get, get, get)
	for _, r := range run.Results {
		if r["status"] != float64(401) {
			t.Fatalf("the first refusal in the list must win: %v", r)
		}
	}
}

func TestAsyncRawWithMixedParallel(t *testing.T) {
	run := runShim(t, kitPath(t), "async_all", `{"id":"1","http":{"method":"PUT","path":"/","raw":true}}`)
	if len(run.Results) != 1 || run.Results[0]["status"] != float64(200) || run.Took > 550*time.Millisecond {
		t.Fatalf("%+v", run)
	}
	body := run.Results[0]["http"].(map[string]any)["body"]
	if body != "YWRhIDcgUFVU" { // "ada 7 PUT"
		t.Fatalf("body %v", body)
	}
}

func TestEventLoopIsKeptBetweenCalls(t *testing.T) {
	ev := `{"id":"1","payload":{"x":1}}`
	run := runShim(t, kitPath(t), "plain_async", ev, ev)
	if len(run.Results) != 2 || sprint(run.Results[0]["payload"]) != sprint(run.Results[1]["payload"]) {
		t.Fatalf("%+v", run)
	}
}

func TestChainRefusesToStart(t *testing.T) {
	kit := kitPath(t)
	for target, want := range map[string]string{"bad_mix": "must be async", "bad_name": "is not a function"} {
		if run := runShim(t, kit, target); run.Ready || !strings.Contains(run.Logs, want) {
			t.Errorf("%s: ready=%v logs=%s", target, run.Ready, run.Logs)
		}
	}
	// A library that declares middlewares without being able to hand them over.
	old := t.TempDir()
	os.MkdirAll(filepath.Join(old, "cactuskit"), 0o700)
	os.WriteFile(filepath.Join(old, "app.py"), []byte("def fn(): return {}\nfn._cactus = {'spec': {'middlewares': ['auth']}}\n"), 0o600)
	os.WriteFile(filepath.Join(old, "shim.py"), shim, 0o600)
	cmd := exec.Command("python3", "shim.py")
	cmd.Dir, cmd.Env = old, append(os.Environ(), "CACTUS_TARGET=app:fn", "PYTHONPATH="+old)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "need cactuskit 0.4") {
		t.Errorf("err=%v out=%s", err, out)
	}
}
