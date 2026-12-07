package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	fpy "github.com/cactus-platform/cactus/build/factory/python"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

const module = `
import sys, time

class C:
    def echo(self, x): print("handling", x, file=sys.stderr); return {"x": x}
    def chatty(self, x): print("plain print", x); return {"x": x}
    def slow(self, **kw): time.sleep(5)
    def boom(self, **kw): raise ValueError("secret detail")
`

func spec(t *testing.T, target string, logs *syncBuf) LaunchSpec {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "shim.py"), fpy.Shim(), 0o600)
	os.WriteFile(filepath.Join(dir, "mod.py"), []byte(module), 0o600)
	s := LaunchSpec{
		Name: target, Cmd: []string{"python3", "shim.py"}, Dir: dir,
		Env: append(os.Environ(), "CACTUS_TARGET=mod:"+target, "PYTHONPATH="+dir),
	}
	if logs != nil {
		s.Logs = logs
	}
	return s
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func event(id, payload string, debug bool) endpoint.Event {
	return endpoint.Event{ID: id, Payload: json.RawMessage(payload), Debug: debug}
}

func TestProcessInvokeAndLogs(t *testing.T) {
	logs := &syncBuf{}
	inst, err := ProcessProvider{}.Launch(context.Background(), spec(t, "C.echo", logs))
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	if inst.InitTime() <= 0 {
		t.Fatal("init time must be reported")
	}
	for i, id := range []string{"a", "b"} { // same instance serves several calls
		res, err := inst.Invoke(context.Background(), event(id, `{"x":`+string(rune('1'+i))+`}`, false))
		if err != nil || res.ID != id || res.Status != 200 || !res.OK() {
			t.Fatalf("call %s: %+v %v", id, res, err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if !strings.Contains(logs.String(), "handling 1") {
		t.Fatalf("stderr must be forwarded as logs: %q", logs.String())
	}
}

func TestErrorsAreSanitizedUnlessDebug(t *testing.T) {
	inst, err := ProcessProvider{}.Launch(context.Background(), spec(t, "C.boom", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	res, _ := inst.Invoke(context.Background(), event("1", `{}`, false))
	if res.Status != 500 || res.Error == nil || strings.Contains(res.Error.Message, "secret") || res.Error.Stack != "" {
		t.Fatalf("sanitized: %+v", res)
	}
	res, _ = inst.Invoke(context.Background(), event("2", `{}`, true))
	if res.Error == nil || !strings.Contains(res.Error.Message, "secret detail") || res.Error.Stack == "" {
		t.Fatalf("debug: %+v", res)
	}
}

func TestTimeoutKillsInstance(t *testing.T) {
	inst, err := ProcessProvider{}.Launch(context.Background(), spec(t, "C.slow", nil))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res, err := inst.Invoke(ctx, event("1", `{}`, false))
	if err != nil || res.Status != 504 || res.Error.Code != "timeout" {
		t.Fatalf("timeout: %+v %v", res, err)
	}
	if !inst.Dead() {
		t.Fatal("instance must be dead after a timeout")
	}
	if _, err := inst.Invoke(context.Background(), event("2", `{}`, false)); err == nil {
		t.Fatal("dead instance must refuse calls")
	}
}

func TestLaunchFailures(t *testing.T) {
	if _, err := (ProcessProvider{}).Launch(context.Background(), LaunchSpec{}); err == nil {
		t.Fatal("empty command")
	}
	_, err := ProcessProvider{ReadyTimeout: 2 * time.Second}.Launch(context.Background(), LaunchSpec{Name: "x", Cmd: []string{"sh", "-c", "exit 0"}})
	if err == nil {
		t.Fatal("process that never says ready must fail")
	}
	s := spec(t, "C.missing", nil)
	if _, err := (ProcessProvider{ReadyTimeout: 5 * time.Second}).Launch(context.Background(), s); err == nil {
		t.Fatal("a function that cannot load must fail to launch")
	}
}

func TestPoolColdThenWarm(t *testing.T) {
	pool := &Pool{Provider: ProcessProvider{}, MaxIdle: 1}
	defer pool.Close()
	s := spec(t, "C.echo", nil)

	_, kind, err := pool.Invoke(context.Background(), "v1", s, event("1", `{"x":1}`, false))
	if err != nil || kind != StartCold {
		t.Fatalf("first: %v %v", kind, err)
	}
	if pool.Idle("v1") != 1 {
		t.Fatalf("idle = %d", pool.Idle("v1"))
	}
	_, kind, err = pool.Invoke(context.Background(), "v1", s, event("2", `{"x":2}`, false))
	if err != nil || kind != StartWarm {
		t.Fatalf("second: %v %v", kind, err)
	}
	if _, kind, _ = pool.Invoke(context.Background(), "v2", s, event("3", `{"x":3}`, false)); kind != StartCold {
		t.Fatal("other key must be cold")
	}
}

func TestPoolDropsDeadAndExpired(t *testing.T) {
	now := time.Unix(0, 0)
	pool := &Pool{Provider: ProcessProvider{}, IdleTTL: time.Minute, Now: func() time.Time { return now }}
	defer pool.Close()
	s := spec(t, "C.echo", nil)

	pool.Invoke(context.Background(), "k", s, event("1", `{"x":1}`, false))
	now = now.Add(2 * time.Minute)
	if _, kind, _ := pool.Invoke(context.Background(), "k", s, event("2", `{"x":1}`, false)); kind != StartCold {
		t.Fatal("expired idle instance must not be reused")
	}

	slow := spec(t, "C.slow", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	pool.Invoke(ctx, "slow", slow, event("3", `{}`, false))
	if pool.Idle("slow") != 0 {
		t.Fatal("a killed instance must not return to the pool")
	}
}

func TestPrewarm(t *testing.T) {
	pool := &Pool{Provider: ProcessProvider{}}
	defer pool.Close()
	if err := pool.Prewarm(context.Background(), "k", spec(t, "C.echo", nil), 2); err != nil {
		t.Fatal(err)
	}
	if pool.Idle("k") != 2 {
		t.Fatalf("idle = %d", pool.Idle("k"))
	}
	if _, kind, _ := pool.Invoke(context.Background(), "k", spec(t, "C.echo", nil), event("1", `{"x":1}`, false)); kind != StartWarm {
		t.Fatal("prewarmed instance must be warm")
	}
}

func TestPrintInFunctionDoesNotBreakProtocol(t *testing.T) {
	logs := &syncBuf{}
	inst, err := ProcessProvider{}.Launch(context.Background(), spec(t, "C.chatty", logs))
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	for _, id := range []string{"a", "b"} {
		res, err := inst.Invoke(context.Background(), event(id, `{"x":1}`, false))
		if err != nil || res.Status != 200 || res.ID != id {
			t.Fatalf("print must not corrupt the protocol: %+v %v", res, err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if !strings.Contains(logs.String(), "plain print 1") {
		t.Fatalf("print() output must arrive as a log line: %q", logs.String())
	}
}

func TestLogSinkAttributesLinesToInvocations(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]string{}
	s := spec(t, "C.echo", nil)
	s.LogSink = func(inv, line string) {
		mu.Lock()
		defer mu.Unlock()
		got[inv] = append(got[inv], line)
	}
	inst, err := ProcessProvider{}.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	inst.Invoke(context.Background(), event("first", `{"x":1}`, false))
	inst.Invoke(context.Background(), event("second", `{"x":2}`, false))
	// no sleep: every line must be attributed by the time Invoke returns
	mu.Lock()
	defer mu.Unlock()
	if len(got["first"]) != 1 || got["first"][0] != "handling 1" || len(got["second"]) != 1 || got["second"][0] != "handling 2" {
		t.Fatalf("lines must be attributed to the invocation that wrote them: %v", got)
	}
}

func TestEnvFuncReachesProcessEnvironment(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	s := spec(t, "C.echo", nil)
	s.Cmd = []string{"python3", "-c", "import os,sys,json; sys.stdout.write(json.dumps({'ready':True})+'\\n'); sys.stdout.flush(); print(os.environ.get('DB_URL','unset'), file=sys.stderr); sys.stdin.read()"}
	got := make(chan string, 1)
	s.LogSink = func(_, line string) { got <- line }
	calls := 0
	s.EnvFunc = func(context.Context) ([]string, error) { calls++; return []string{"DB_URL=postgres://secret"}, nil }
	inst, err := ProcessProvider{}.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	select {
	case line := <-got:
		if line != "postgres://secret" || calls != 1 {
			t.Fatalf("env: %q calls=%d", line, calls)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("process did not report its environment")
	}

	s.EnvFunc = func(context.Context) ([]string, error) { return nil, errors.New("vault down") }
	if _, err := (ProcessProvider{}).Launch(context.Background(), s); err == nil || !strings.Contains(err.Error(), "vault down") {
		t.Fatalf("env failure must stop the launch: %v", err)
	}
}

func TestNoLogLineIsLostOrMisattributedUnderLoad(t *testing.T) {
	var mu sync.Mutex
	orphans, total := 0, 0
	s := spec(t, "C.echo", nil)
	s.LogSink = func(inv, _ string) {
		mu.Lock()
		defer mu.Unlock()
		total++
		if inv == "" {
			orphans++
		}
	}
	inst, err := ProcessProvider{}.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	for i := 0; i < 200; i++ {
		inst.Invoke(context.Background(), event(fmt.Sprint("e", i), `{"x":1}`, false))
	}
	mu.Lock()
	defer mu.Unlock()
	if total != 200 || orphans != 0 {
		t.Fatalf("lines=%d orphans=%d", total, orphans)
	}
}

func TestPoolRetireAndSweep(t *testing.T) {
	now := time.Unix(0, 0)
	pool := &Pool{Provider: ProcessProvider{}, IdleTTL: time.Minute, Now: func() time.Time { return now }}
	defer pool.Close()
	s := spec(t, "C.echo", nil)
	pool.Prewarm(context.Background(), "fn@a#v1", s, 1)
	pool.Prewarm(context.Background(), "fn@b#v1", s, 1)

	pool.RetireMatching(func(k string) bool { return strings.HasSuffix(k, "@a#v1") })
	if pool.Idle("fn@a#v1") != 0 || pool.Idle("fn@b#v1") != 1 {
		t.Fatalf("retire: a=%d b=%d", pool.Idle("fn@a#v1"), pool.Idle("fn@b#v1"))
	}

	now = now.Add(2 * time.Minute) // fn@b#v1 is never used again; releasing elsewhere sweeps it
	pool.Prewarm(context.Background(), "fn@c#v1", s, 1)
	if pool.Idle("fn@b#v1") != 0 || pool.Idle("fn@c#v1") != 1 {
		t.Fatalf("sweep: b=%d c=%d", pool.Idle("fn@b#v1"), pool.Idle("fn@c#v1"))
	}
}

func TestPathParamsReachTheFunction(t *testing.T) {
	inst, err := ProcessProvider{}.Launch(context.Background(), spec(t, "C.echo", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	ev := event("p", `{"x":"from-payload"}`, false)
	ev.Params = map[string]string{"x": "from-path"} // the path wins over the payload
	res, err := inst.Invoke(context.Background(), ev)
	if err != nil || !strings.Contains(string(res.Payload), "from-path") {
		t.Fatalf("res = %s %+v, %v", res.Payload, res.Error, err)
	}
}
