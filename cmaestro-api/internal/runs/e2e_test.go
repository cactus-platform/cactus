package runs_test

import (
	"bytes"
	"cmaestro-api/internal/addresses"
	"cmaestro-api/internal/api/gateway"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/runs"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/build/lookup/pyanalyzer"
	"github.com/cactus-platform/cactus/build/workflow"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const app = `
import os, pathlib, time
from cactuskit import StepError, cactuize, cactus, chain, cron, current_run, http, queue, step, webhook

def note(line):
    with open(os.environ["NOTES"], "a") as f:
        f.write(line + "\n")

@cactuize(triggers=[http("POST", "/")], network="cactus")
def order(id: str):
    return {"run": cactus.enqueue("mail", {"id": id})}

@cactuize(triggers=[queue("mail")], retries=0, on_success=[queue("done")], on_error=["alert"])
def send(id: str):
    note(f"send {id}")
    if id == "bad":
        raise ValueError("no")
    return {"id": id, "by": "send"}

@cactuize(triggers=[queue("done")])
def done(id: str, by: str):
    note(f"done {id} {by}")

@cactuize(triggers=[queue("alerts")])
def alert(error, input, function):
    note(f"alert {function} {input['id']} {error['code']}")

@cactuize(triggers=[webhook("github", secret="GITHUB_SECRET")])
def pushed(payload, event):
    note(f"pushed {event} {payload['ref']}")

@cactuize(triggers=[queue("slow")], retries=0)
def slow():
    note(f"slow {current_run().attempt}")
    if current_run().attempt == 1:
        time.sleep(30)

@cactuize(triggers=[cron("* * * * *")])
def tick():
    note("tick " + current_run().scheduled_at.isoformat())

@cactuize(triggers=[http("POST")])
def charge(id):
    note(f"charge {id}")
    return {"payment": "p-" + id}

@cactuize(triggers=[http("POST")])
def ship(payment, by):
    note(f"ship {payment} {by}")
    if by == "mallory":
        raise ValueError("no")
    return ["box"]

@cactuize(triggers=[http("POST")])
def refund(payment, why):
    note(f"refund {payment} {why}")

@cactuize(triggers=[http("POST")], network="cactus")
def approve(run, by):
    cactus.send_event(run, "approval", {"by": by})

short = chain(charge, "note_payment", triggers=[queue("short")])

@cactuize(triggers=[http("POST")])
def note_payment(payment):
    note(f"paid {payment}")

@cactuize(workflow=True, triggers=[http("POST")])
def trip(id):
    p = step.start(charge, {"id": id}, name="pay")
    step.sleep(1)
    by = step.wait_for("approval", timeout="1d")["by"]
    try:
        step.call(ship, {"payment": p.result()["payment"], "by": by})
    except StepError as e:
        step.call(refund, {"payment": p.result()["payment"], "why": e.code})
        return "refunded"
    return "shipped"

@cactuize(workflow=True, triggers=[http("POST")])
def drifts():
    note("drifts")
    with open(os.environ["NOTES"]) as f:
        n = f.read().count("drifts")
    step.sleep(0.1, name=f"step{n}")
`

const buy = `
triggers: [{ http: POST / }]
steps:
  charge: { call: charge, input: { id: "${input.id}" } }
  approval: { after: charge, wait_for: { event: approval, timeout: 1d } }
  ship:
    after: approval
    call: ship
    input: { payment: "${steps.charge.payment}", by: "${steps.approval.by}" }
    on_error: refund
  refund: { call: refund, input: { payment: "${steps.charge.payment}", why: "${error.code}" } }
output: { payment: "${steps.charge.payment}", shipped: "${steps.ship}" }
`

// world is an API with real function processes, without images and pods.
type world struct {
	*testing.T
	url, notes, scheduler string
	project               uuid.UUID
	mu                    sync.Mutex
	releases              map[crn.UUID][]endpoint.Target
	live                  crn.UUID
}

func newWorld(t *testing.T, scheduler string) *world {
	return &world{T: t, scheduler: scheduler, project: uuid.New(), releases: map[crn.UUID][]endpoint.Target{}}
}

// open serves the API of a project named shop. port is that of its scheduler.
func (w *world) open(token string, port int, launch func(endpoint.Target) sandbox.LaunchSpec) (*httptest.Server, *runs.Service) {
	w.Helper()
	r := chi.NewRouter()
	srv := httptest.NewServer(r)
	w.Cleanup(srv.Close)
	pool := &sandbox.Pool{Provider: sandbox.ProcessProvider{}}
	w.Cleanup(pool.Close)
	inv := &invoke.Invoker{Aliases: w, Versions: w, Releases: w, Runner: pool, Env: variables{"GITHUB_SECRET": "s3cret"}, Passes: pass.Keys{Current: []byte(strings.Repeat("k", 40))}}
	inv.Launch = func(t endpoint.Target, _ []string) (string, sandbox.LaunchSpec) {
		spec := launch(t)
		spec.Env = append(spec.Env, "CACTUS_API="+srv.URL)
		return t.Version.String(), spec
	}
	svc := &runs.Service{Scheduler: runs.Scheduler{URL: fmt.Sprintf("http://127.0.0.1:%d", port), Token: token}, Invoker: inv,
		Environments: func(context.Context) ([]runs.Environment, error) {
			return []runs.Environment{{Project: w.project, Name: "prod"}}, nil
		}}
	inv.Start = svc.Start
	guard := auth.Guard{Auth: &auth.Authenticator{Admin: "admin-admin-admin-admin-admin", Passes: inv.Passes, Functions: inv}}
	places := &addresses.Service{Table: &addresses.Memory{}, Projects: func(context.Context) ([]addresses.Project, error) {
		return []addresses.Project{{ID: w.project, Name: "shop"}}, nil
	}}
	if _, err := places.Add(context.Background(), w.project, "api.shop.example", "prod", "", true); err != nil {
		w.Fatal(err)
	}
	front := &gateway.Handler{Addresses: places, Invoker: inv, Guard: guard, Runs: svc, ProjectID: func(context.Context, string) (string, error) { return w.project.String(), nil }}
	r.Use(front.Hosts)
	svc.Register(r)
	front.Register(r)
	return srv, svc
}

func (w *world) Lookup(context.Context, crn.CRN, string) (catalog.Alias, catalog.Release, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return catalog.Alias{Name: "prod", Kind: catalog.AliasEnv}, w.of(w.live), nil
}

func (w *world) of(id crn.UUID) catalog.Release {
	return catalog.Release{ID: crn.CRN{Service: crn.ServiceRelease, Type: crn.TypeRelease, ID: id}, Project: crn.CRN{Service: crn.ServiceProject, Type: crn.TypeProject, ID: crn.UUID(w.project)}}
}

func (w *world) Release(_ context.Context, id crn.CRN) (catalog.Release, error) {
	return w.of(id.ID), nil
}

func (w *world) Targets(_ context.Context, r catalog.Release) ([]endpoint.Target, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.releases[r.ID.ID], nil
}

// serve deploys the functions that keep says yes to.
func (w *world) serve(keep func(name string) bool) {
	files := fstest.MapFS{"app.py": {Data: []byte(app)}, "workflows/buy.yaml": {Data: []byte(buy)}}
	res, err := pyanalyzer.Analyzer{}.Analyze(context.Background(), files, ".")
	if err != nil || len(res.Diagnostics) > 0 {
		w.Fatal(err, res.Diagnostics)
	}
	functions := res.Functions()
	graphs, bad, err := workflow.Find(files, ".")
	functions = append(functions, graphs...)
	if bad = append(bad, workflow.Check(functions)...); err != nil || len(bad) > 0 {
		w.Fatal(err, bad)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.live = crn.NewUUID()
	for _, s := range functions {
		if keep(s.Name) {
			w.releases[w.live] = append(w.releases[w.live], endpoint.Target{Version: crn.CRN{Service: crn.ServiceFunction, Type: crn.TypeFunctionVersion, ID: crn.NewUUID()}, Spec: s})
		}
	}
}

func (w *world) lines(prefix string) []string {
	b, _ := os.ReadFile(w.notes)
	return slices.DeleteFunc(strings.Split(string(b), "\n"), func(l string) bool { return l == "" || !strings.HasPrefix(l, prefix) })
}

func (w *world) until(most time.Duration, what string, ok func() bool) {
	w.Helper()
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	b, _ := os.ReadFile(w.notes)
	w.Fatalf("%s did not happen; notes:\n%s", what, b)
}

func (w *world) start(api, token, sqlPort string, port int) *exec.Cmd {
	cmd := exec.Command(w.scheduler)
	cmd.Env = append(os.Environ(), "CMAESTRO_API_URL="+api, "CMAESTRO_SCHEDULER_TOKEN="+token, "CMAESTRO_SQL_ENDPOINT=127.0.0.1", "CMAESTRO_SQL_PORT="+sqlPort,
		"CMAESTRO_SQL_USER=test", "CMAESTRO_SQL_PASSWD=test", "CMAESTRO_SQL_DATABASE=test", fmt.Sprintf("PORT=%d", port), "SCHEDULER_POLL=1s")
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		w.Fatal(err)
	}
	w.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

type variables map[string]string

func (v variables) Names(context.Context, crn.CRN, string) ([]string, error)     { return nil, nil }
func (v variables) Fingerprint(context.Context, crn.CRN, string) (string, error) { return "", nil }
func (v variables) Resolve(context.Context, crn.CRN, string) (invoke.Vars, error) {
	return invoke.Vars{Env: v}, nil
}

// Two real schedulers, a real database and real functions. It needs CACTUS_TEST_SCHEDULER,
// a built scheduler, CACTUS_TEST_POSTGRES and CACTUSKIT_PYTHON, and takes over a minute,
// because a schedule cannot be faster.
func TestEndToEnd(t *testing.T) {
	scheduler, sqlPort, kit := os.Getenv("CACTUS_TEST_SCHEDULER"), os.Getenv("CACTUS_TEST_POSTGRES"), os.Getenv("CACTUSKIT_PYTHON")
	if scheduler == "" || sqlPort == "" || kit == "" {
		t.Skip("CACTUS_TEST_SCHEDULER, CACTUS_TEST_POSTGRES or CACTUSKIT_PYTHON is not set")
	}
	const token = "a-token-for-the-test-only-0123"
	dir := t.TempDir()
	w := newWorld(t, scheduler)
	w.notes = filepath.Join(dir, "notes")
	shim, err := os.ReadFile("../../../build/factory/python/shim.py")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string][]byte{"shim.py": shim, "app.py": []byte(app)} {
		if err := os.WriteFile(filepath.Join(dir, name), text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.serve(func(string) bool { return true })

	ports := []int{freePort(t), freePort(t)}
	srv, svc := w.open(token, ports[0], func(t endpoint.Target) sandbox.LaunchSpec {
		return sandbox.LaunchSpec{Name: t.Spec.Name, Dir: dir, Cmd: []string{"python3", "shim.py"}, Env: append(os.Environ(),
			"CACTUS_TARGET=app:"+t.Spec.Name, "PYTHONPATH="+kit, "PYTHONDONTWRITEBYTECODE=1", "NOTES="+w.notes)}
	})

	first := w.start(srv.URL, token, sqlPort, ports[0])
	second := w.start(srv.URL, token, sqlPort, ports[1])
	w.until(10*time.Second, "the start of the schedulers", func() bool { return svc.Scheduler.Ping(context.Background()) == nil })

	post := func(function string, input map[string]string, status int) string {
		t.Helper()
		body, _ := json.Marshal(input)
		req, _ := http.NewRequest("POST", srv.URL+"/run/"+w.project.String()+"/prod/"+function, bytes.NewReader(body))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct{ Run string }
		if json.NewDecoder(res.Body).Decode(&out); res.StatusCode != status {
			t.Fatalf("%s: status %d %+v", function, res.StatusCode, out)
		}
		return out.Run
	}
	order := func(id string) string { t.Helper(); return post("order", map[string]string{"id": id}, 200) }
	env := runs.Environment{Project: w.project, Name: "prod"}
	state := func(id string) runs.Run {
		run, err := svc.Scheduler.Get(context.Background(), w.project, uuid.MustParse(id))
		if err != nil {
			t.Log(err)
		}
		return run
	}

	// Two workflows wait for approval while every scheduler dies and another release goes live.
	good, refused := post("buy", map[string]string{"id": "g"}, 202), post("buy", map[string]string{"id": "r"}, 202)
	if _, err := svc.Create(context.Background(), runs.Order{Environment: env, Queue: "short", Input: json.RawMessage(`{"id":"s"}`)}); err != nil {
		t.Fatal(err)
	}
	w.until(20*time.Second, "the chain", func() bool { return slices.Contains(w.lines("paid"), "paid p-s") })
	far, farther := post("trip", map[string]string{"id": "t"}, 202), post("trip", map[string]string{"id": "u"}, 202)
	lost := post("drifts", nil, 202)
	w.until(20*time.Second, "the mismatch", func() bool { return state(lost).ErrorCode == "replay_mismatch" })
	for _, id := range []string{far, farther} {
		w.until(20*time.Second, "the wait in code", func() bool {
			s := state(id).Steps
			return len(s) == 3 && s[0].State == "succeeded" && s[2].State == "running"
		})
	}
	for _, id := range []string{good, refused} {
		w.until(20*time.Second, "the wait", func() bool { s := state(id).Steps; return len(s) == 2 && s[1].State == "running" })
	}
	// A webhook is sent twice, and once by someone without the secret.
	for i, secret := range []string{"s3cret", "s3cret", "guess"} {
		body := `{"ref":"main"}`
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		req, _ := http.NewRequest("POST", srv.URL+[]string{"/pushed", "/a/shop/prod/pushed", "/pushed"}[i], strings.NewReader(body))
		if i != 1 { // on the domain of the project, and once at its path
			req.Host = "api.shop.example"
		}
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		req.Header.Set("X-GitHub-Event", "push")
		req.Header.Set("X-GitHub-Delivery", "d1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if want := []int{202, 202, 401}[i]; res.StatusCode != want {
			t.Errorf("webhook %d: %d", i, res.StatusCode)
		}
	}
	w.until(20*time.Second, "the webhook", func() bool { return slices.Contains(w.lines("pushed"), "pushed push main") })
	id := order("a")
	w.until(20*time.Second, "on_success", func() bool { return slices.Contains(w.lines("done"), "done a send") })
	bad := order("bad")
	w.until(20*time.Second, "on_error", func() bool { return slices.Contains(w.lines("alert"), "alert send bad handler_error") })
	run, err := svc.Scheduler.Get(context.Background(), w.project, uuid.MustParse(id))
	if err != nil || run.State != "succeeded" || run.Function != "send" || len(run.History) != 1 || run.Creator != w.project.String()+"/prod/order" {
		t.Errorf("%+v %v", run, err)
	}
	if _, err := svc.Scheduler.Restart(context.Background(), w.project, uuid.MustParse(bad)); err != nil {
		t.Error(err)
	}
	w.until(20*time.Second, "the restart", func() bool { return len(w.lines("send bad")) == 2 })

	// Whichever scheduler has the Run dies without a word: the other one takes over.
	if _, err := svc.Create(context.Background(), runs.Order{Environment: env, Queue: "slow"}); err != nil {
		t.Fatal(err)
	}
	w.until(20*time.Second, "the slow run", func() bool { return len(w.lines("slow")) == 1 })
	_ = first.Process.Kill()
	_ = second.Process.Kill()
	third := w.start(srv.URL, token, sqlPort, ports[1])
	svc.Scheduler.URL = fmt.Sprintf("http://127.0.0.1:%d", ports[1])
	w.until(100*time.Second, "taking over", func() bool { return slices.Contains(w.lines("slow"), "slow 2") })

	w.serve(func(name string) bool { return name != "ship" && name != "refund" && name != "buy" && name != "trip" })
	post("approve", map[string]string{"run": good, "by": "ada"}, 200)
	post("approve", map[string]string{"run": refused, "by": "mallory"}, 200)
	for id, want := range map[string]string{good: `{"payment":"p-g","shipped":["box"]}`, refused: `{"payment":"p-r","shipped":null}`} {
		w.until(20*time.Second, "the end of the workflow", func() bool { return state(id).State == "succeeded" })
		var got bytes.Buffer
		if run := state(id); json.Compact(&got, run.Result) != nil || got.String() != want {
			t.Errorf("%s: %+v", got.String(), run)
		}
	}
	post("approve", map[string]string{"run": far, "by": "eve"}, 200)
	post("approve", map[string]string{"run": farther, "by": "mallory"}, 200)
	for id, want := range map[string]string{far: `"shipped"`, farther: `"refunded"`} {
		w.until(30*time.Second, "the end of the workflow in code", func() bool { return state(id).State == "succeeded" })
		if run := state(id); string(run.Result) != want || len(run.History) != 1 {
			t.Errorf("%+v", run)
		}
	}
	if n := len(w.lines("charge t")) + len(w.lines("charge u")); n != 2 {
		t.Errorf("%d charges", n)
	}
	if !slices.Contains(w.lines("refund"), "refund p-u handler_error") {
		t.Error(w.lines("refund"))
	}
	for _, want := range []string{"ship p-g ada", "ship p-r mallory"} {
		if !slices.Contains(w.lines("ship"), want) {
			t.Errorf("%s: %v", want, w.lines("ship"))
		}
	}

	// By now the clock passed a minute at least once, with one Run for each.
	w.until(70*time.Second, "a tick", func() bool { return len(w.lines("tick")) > 0 })
	ticks := w.lines("tick")
	if slices.Sort(ticks); len(slices.Compact(slices.Clone(ticks))) != len(ticks) {
		t.Errorf("a tick ran twice: %v", ticks)
	}
	w.serve(func(name string) bool { return name != "tick" }) // as a rollback does
	time.Sleep(2 * time.Second)
	n := len(w.lines("tick"))
	time.Sleep(time.Until(time.Now().Truncate(time.Minute).Add(63 * time.Second)))
	if got := len(w.lines("tick")); got != n {
		t.Errorf("%d ticks after the function was gone", got-n)
	}
	_ = third.Process.Signal(syscall.SIGTERM)
	if err := third.Wait(); err != nil {
		t.Errorf("stopping: %v", err)
	}
	if n := len(w.lines("pushed")); n != 1 {
		t.Errorf("the webhook ran %d times", n)
	}
}
