package runs_test

import (
	"bytes"
	"cmaestro-api/internal/api/gateway"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/runs"
	"context"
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
from cactuskit import cactuize, cactus, cron, current_run, http, queue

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

@cactuize(triggers=[queue("slow")], retries=0)
def slow():
    note(f"slow {current_run().attempt}")
    if current_run().attempt == 1:
        time.sleep(30)

@cactuize(triggers=[cron("* * * * *")])
def tick():
    note("tick " + current_run().scheduled_at.isoformat())
`

// world is an API with real function processes, without images and pods.
type world struct {
	*testing.T
	url, notes, scheduler string
	project               uuid.UUID
	mu                    sync.Mutex
	targets               []endpoint.Target
	release               crn.UUID
}

func (w *world) Lookup(context.Context, crn.CRN, string) (catalog.Alias, catalog.Release, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return catalog.Alias{Name: "prod", Kind: catalog.AliasEnv}, catalog.Release{ID: crn.CRN{Service: crn.ServiceRelease, Type: crn.TypeRelease, ID: w.release}}, nil
}

func (w *world) Targets(context.Context, catalog.Release) ([]endpoint.Target, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.targets, nil
}

// serve deploys the functions that keep says yes to.
func (w *world) serve(keep func(name string) bool) {
	res, err := pyanalyzer.Analyzer{}.Analyze(context.Background(), fstest.MapFS{"app.py": {Data: []byte(app)}}, ".")
	if err != nil || len(res.Diagnostics) > 0 {
		w.Fatal(err, res.Diagnostics)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.release, w.targets = crn.NewUUID(), nil
	for _, s := range res.Functions() {
		if keep(s.Name) {
			w.targets = append(w.targets, endpoint.Target{Version: crn.CRN{Service: crn.ServiceFunction, Type: crn.TypeFunctionVersion, ID: crn.NewUUID()}, Spec: s})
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
	w := &world{T: t, notes: filepath.Join(dir, "notes"), scheduler: scheduler, project: uuid.New()}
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
	r := chi.NewRouter()
	srv := httptest.NewServer(r)
	defer srv.Close()
	pool := &sandbox.Pool{Provider: sandbox.ProcessProvider{}}
	defer pool.Close()
	inv := &invoke.Invoker{Aliases: w, Versions: w, Runner: pool, Passes: pass.Keys{Current: []byte(strings.Repeat("k", 40))}}
	inv.Launch = func(t endpoint.Target, _ []string) (string, sandbox.LaunchSpec) {
		return t.Version.String(), sandbox.LaunchSpec{Name: t.Spec.Name, Dir: dir, Cmd: []string{"python3", "shim.py"}, Env: append(os.Environ(),
			"CACTUS_TARGET=app:"+t.Spec.Name, "PYTHONPATH="+kit, "PYTHONDONTWRITEBYTECODE=1", "NOTES="+w.notes, "CACTUS_API="+srv.URL)}
	}
	svc := &runs.Service{Scheduler: runs.Scheduler{URL: fmt.Sprintf("http://127.0.0.1:%d", ports[0]), Token: token}, Invoker: inv,
		Environments: func(context.Context) ([]runs.Environment, error) { return []runs.Environment{{Project: w.project, Name: "prod"}}, nil }}
	svc.Register(r)
	guard := auth.Guard{Auth: &auth.Authenticator{Admin: "admin-admin-admin-admin-admin", Passes: inv.Passes, Functions: inv}}
	(&gateway.Handler{Invoker: inv, Guard: guard, Runs: svc, ProjectID: func(context.Context, string) (string, error) { return w.project.String(), nil }}).Register(r)

	first := w.start(srv.URL, token, sqlPort, ports[0])
	second := w.start(srv.URL, token, sqlPort, ports[1])
	w.until(10*time.Second, "the start of the schedulers", func() bool { return svc.Scheduler.Ping(context.Background()) == nil })

	order := func(id string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"id": id})
		req, _ := http.NewRequest("POST", srv.URL+"/run/"+w.project.String()+"/prod/order", bytes.NewReader(body))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct{ Run string }
		if json.NewDecoder(res.Body).Decode(&out); res.StatusCode != 200 || out.Run == "" {
			t.Fatalf("status %d %+v", res.StatusCode, out)
		}
		return out.Run
	}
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
	env := runs.Environment{Project: w.project, Name: "prod"}
	if _, err := svc.Create(context.Background(), runs.Order{Environment: env, Queue: "slow"}); err != nil {
		t.Fatal(err)
	}
	w.until(20*time.Second, "the slow run", func() bool { return len(w.lines("slow")) == 1 })
	_ = first.Process.Kill()
	_ = second.Process.Kill()
	third := w.start(srv.URL, token, sqlPort, ports[1])
	svc.Scheduler.URL = fmt.Sprintf("http://127.0.0.1:%d", ports[1])
	w.until(100*time.Second, "taking over", func() bool { return slices.Contains(w.lines("slow"), "slow 2") })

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
}
