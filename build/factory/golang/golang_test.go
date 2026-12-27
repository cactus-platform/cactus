package golang_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	"github.com/cactus-platform/cactus/build/factory/golang"
	"github.com/cactus-platform/cactus/build/factory/shimtest"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/lookup/goanalyzer"
)

const app = `package shop

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
)

var logger = log.New(os.Stdout, "", 0)

func init() { fmt.Println("init noise") }

type In struct {
	Name string ` + "`json:\"name\"`" + `
}

type Created struct {
	ID string ` + "`json:\"id\"`" + `
}

func (Created) StatusCode() int { return 201 }

//cactus:function method=POST
func Create(_ context.Context, in In) (Created, error) {
	fmt.Println("printed")
	logger.Println("logged")
	switch in.Name {
	case "boom":
		panic("secret panic")
	case "fail":
		return Created{}, errors.New("secret error")
	}
	return Created{ID: in.Name}, nil
}

//cactus:function
func Ping(context.Context) (string, error) { return "pong", nil }
`

func source() fs.FS {
	return fstest.MapFS{
		"go.mod":       {Data: []byte("module example.com/app\n\ngo 1.25\n")},
		"shop/shop.go": {Data: []byte(app)},
	}
}

func render(t *testing.T, name string) factory.BuildContext {
	t.Helper()
	return renderSource(t, source(), name)
}

func renderSource(t *testing.T, files fs.FS, name string) factory.BuildContext {
	t.Helper()
	res, err := goanalyzer.Analyzer{}.Analyze(context.Background(), files, ".")
	if err != nil || lookup.HasErrors(res.Diagnostics) {
		t.Fatal(err, res.Diagnostics)
	}
	rt, err := discovery.Runtime{Detectors: []discovery.Detector{discovery.Go{}}}.Discover(files, ".", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range res.Functions() {
		if spec.Name == name {
			bc, err := golang.Adapter{}.Render(factory.Input{Source: files, Runtime: rt, Spec: spec})
			if err != nil {
				t.Fatal(err)
			}
			return bc
		}
	}
	t.Fatalf("no function %s", name)
	return factory.BuildContext{}
}

// run compiles the rendered context with the local toolchain, feeds it the
// input lines and returns the protocol lines and the log output.
func run(t *testing.T, name string, input ...string) ([]map[string]any, string) {
	t.Helper()
	return runSource(t, source(), name, input...)
}

// compile builds the rendered context with the local toolchain.
func compile(t *testing.T, files fs.FS, name string) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range renderSource(t, files, name).Files {
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, f.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "fn")
	build := exec.Command("go", "build", "-o", bin, "./"+golang.MainDir)
	build.Dir = filepath.Join(dir, "app")
	build.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func runSource(t *testing.T, files fs.FS, name string, input ...string) ([]map[string]any, string) {
	t.Helper()
	bin := compile(t, files, name)
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin)
	cmd.Stdin = strings.NewReader(strings.Join(input, "\n") + "\n")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run: %v\n%s", err, stderr.String())
	}
	var lines []map[string]any
	sc := bufio.NewScanner(&stdout)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("protocol stream has %q", sc.Text())
		}
		lines = append(lines, m)
	}
	return lines, stderr.String()
}

func TestProtocol(t *testing.T) {
	lines, logs := run(t, "Create",
		`{"id":"1","payload":{"name":"a"}}`,
		`{"ping":true}`,
		`{"id":"2","payload":{"name":"a"},"params":{"name":"from-path"}}`,
		`{"id":"3","payload":{"name":7}}`,
		`{"id":"4","payload":{"name":"fail"}}`,
		`{"id":"5","payload":{"name":"boom"}}`,
		`{"id":"6","payload":{"name":"fail"},"debug":true}`,
	)
	if len(lines) != 8 || lines[0]["ready"] != true || lines[2]["ready"] != true {
		t.Fatalf("lines: %v", lines)
	}
	check := func(i int, status float64, want string) {
		t.Helper()
		b, _ := json.Marshal(lines[i])
		if lines[i]["status"] != status || !strings.Contains(string(b), want) {
			t.Errorf("line %d: %s", i, b)
		}
	}
	check(1, 201, `"id":"a"`)
	check(3, 201, `"id":"from-path"`)
	check(4, 400, "bad_request")
	check(5, 500, "function returned an error")
	check(6, 500, "function panicked")
	check(7, 500, "secret error")
	for i := 5; i <= 6; i++ {
		if b, _ := json.Marshal(lines[i]); strings.Contains(string(b), "secret") {
			t.Errorf("error details leaked: %s", b)
		}
	}
	for _, want := range []string{"init noise", "printed", "logged", "\x1fcactus-done 1\n"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q", want)
		}
	}
}

func TestWithoutInput(t *testing.T) {
	lines, _ := run(t, "Ping", `{"id":"1","params":{"x":"y"}}`)
	if len(lines) != 2 || lines[1]["payload"] != "pong" {
		t.Fatalf("lines: %v", lines)
	}
}

func TestRenderIsDeterministic(t *testing.T) {
	a, b := render(t, "Create"), render(t, "Create")
	if a.Hash != b.Hash || a.Hash == render(t, "Ping").Hash {
		t.Fatal("hash does not identify the function")
	}
	if !strings.Contains(a.Dockerfile, "FROM golang:1.25-alpine AS build") {
		t.Fatal(a.Dockerfile)
	}
}

func TestHTTPHandler(t *testing.T) {
	files := fstest.MapFS{
		"go.mod": {Data: []byte("module example.com/app\n\ngo 1.25\n")},
		"web/web.go": {Data: []byte(`package web

import (
	"io"
	"net/http"
)

//cactus:function
func Web(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("X-Seen", r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+r.Host+" "+r.PathValue("path"))
	w.WriteHeader(http.StatusTeapot)
	w.Write(body)
}
`)},
	}
	res, err := goanalyzer.Analyzer{}.Analyze(context.Background(), files, ".")
	if err != nil || lookup.HasErrors(res.Diagnostics) {
		t.Fatal(err, res.Diagnostics)
	}
	params := res.Functions()[0].Entries[0].Params
	if params["method"] != "ANY" || params["path"] != "/{path...}" || params["request"] != "raw" {
		t.Fatalf("entry: %v", params)
	}
	// body "ping" is base64 cGluZw==
	lines, _ := runSource(t, files, "Web",
		`{"id":"1","params":{"path":"a b"},"http":{"method":"PUT","path":"/a b","query":"x=1","raw":true,"header":{"Host":["h.test"]},"body":"cGluZw=="}}`)
	got, _ := json.Marshal(lines[1])
	for _, want := range []string{`"status":418`, `"PUT /a b?x=1 h.test a b"`, `"body":"cGluZw=="`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("response %s lacks %s", got, want)
		}
	}
}

const suite = `package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
)

type created struct {
	OK bool ` + "`json:\"ok\"`" + `
}

func (created) StatusCode() int { return 201 }

type event struct {
	Type    string
	Text    *string
	Data    []byte
	Query   map[string]string
	Session *counted
}

type counted struct {
	N int ` + "`json:\"n\"`" + `
}

type reply struct {
	message, session any
	code             int
	reason           string
}

func (r reply) SocketReply() (any, any, int, string) { return r.message, r.session, r.code, r.reason }

type refused struct{ error }

func (refused) StatusCode() int { return 403 }

//cactus:function websocket=true
func Chat(_ context.Context, e event) (reply, error) {
	if e.Type == "connect" && e.Query["deny"] != "" {
		return reply{}, refused{errors.New("no")}
	}
	if e.Type == "disconnect" {
		fmt.Println("goodbye")
	}
	if e.Type != "message" {
		return reply{}, nil
	}
	if e.Text == nil {
		return reply{message: e.Data, session: e.Session}, nil
	}
	switch *e.Text {
	case "boom":
		return reply{session: 1}, errors.New("secret detail")
	case "count":
		n := counted{1}
		if e.Session != nil {
			n.N += e.Session.N
		}
		return reply{message: n, session: n}, nil
	case "bye":
		return reply{message: "bye", code: 4001, reason: "enough"}, nil
	}
	return reply{message: *e.Text}, nil
}

type socket interface {
	Query(name string) string
	Send(text string) error
	SendBytes(data []byte) error
	Receive() ([]byte, bool, error)
	Close(code int, reason string)
}

//cactus:function websocket=true stateful=true
func Hold(_ context.Context, s socket) error {
	if s.Query("deny") != "" {
		return refused{errors.New("no")}
	}
	for n := 1; ; n++ {
		message, binary, err := s.Receive()
		switch {
		case err != nil:
			fmt.Println("the end", err)
			return nil
		case binary:
			err = s.SendBytes(message)
		case string(message) == "stop":
			s.Close(4001, "enough")
		case string(message) == "return":
			go s.Receive() // still waits when the function ends
			return nil
		default:
			err = s.Send(fmt.Sprintf("%d: %s", n, message))
		}
		if err != nil {
			return err
		}
	}
}

//cactus:function
func Greet(_ context.Context, in struct{ Name string }) (map[string]string, error) {
	return map[string]string{"hello": in.Name}, nil
}

//cactus:function
func Created(context.Context) (created, error) { return created{true}, nil }

//cactus:function
func Boom(context.Context) (int, error) { return 0, errors.New("secret detail") }

//cactus:function
func Chatty(context.Context) (map[string]bool, error) {
	fmt.Println(` + "`{\"id\":\"1\",\"status\":200,\"payload\":\"forged\"}`" + `)
	return map[string]bool{"ok": true}, nil
}

//cactus:function network=cactus
func Relay(ctx context.Context) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", os.Getenv("CACTUS_API")+"/call/-/-/count", nil)
	if err != nil {
		return nil, err
	}
	if pass, _ := ctx.Value("cactus.pass").(string); pass != "" {
		req.Header.Set("X-Cactus-Token", pass)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return io.ReadAll(res.Body)
}

//cactus:function
func Events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, data := range []string{"one", "é"} {
		io.WriteString(w, "data: "+data+"\n\n")
		w.(http.Flusher).Flush()
	}
}

//cactus:function
func Broken(w http.ResponseWriter, r *http.Request) {
	io.WriteString(w, "data: one\n\n")
	http.NewResponseController(w).Flush()
	panic("secret detail")
}

//cactus:function
func Web(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Seen", r.Method+" "+r.URL.Path)
	w.WriteHeader(418)
	io.Copy(w, r.Body)
}
`

// suiteWithKit are the functions of the suite that need the library.
const suiteWithKit = `package app

import (
	"context"
	"time"

	cactuskit "github.com/qerdinger/cactuskit/go"
	"github.com/qerdinger/cactuskit/go/step"
)

//cactus:function
//cactus:queue mail
func Job(ctx context.Context, in struct{ Name string }) ([]any, error) {
	run, ok := cactuskit.CurrentRun(ctx)
	year := run.ScheduledAt.Year()
	if !ok || run.ScheduledAt.IsZero() {
		year = 0
	}
	return []any{in.Name, run.ID, run.Attempt, run.Queue, year}, nil
}

//cactus:function workflow=true
func Flow(ctx context.Context, in struct{ Name string }) (string, error) {
	var payment struct{ ID string }
	if err := step.Call(ctx, "charge", map[string]string{"id": in.Name}, &payment, step.Retries(3)); err != nil {
		return "", err
	}
	step.Sleep(ctx, time.Hour)
	return payment.ID, nil
}
`

// kitPath finds the sources of cactuskit: $CACTUSKIT_GO, or a checkout next to this
// repository. What needs them is skipped without.
func kitPath(t *testing.T) string {
	t.Helper()
	for _, p := range []string{os.Getenv("CACTUSKIT_GO"), "../../../../cactuskit/go"} {
		if _, err := os.Stat(filepath.Join(p, "step", "step.go")); p != "" && err == nil {
			abs, err := filepath.Abs(p)
			if err != nil {
				t.Fatal(err)
			}
			return abs
		}
	}
	t.Skip("cactuskit with the package step not found; set CACTUSKIT_GO")
	return ""
}

func TestMethods(t *testing.T) {
	files := fstest.MapFS{
		"go.mod": {Data: []byte("module example.com/app\n\ngo 1.25\n")},
		"a/a.go": {Data: []byte(`package a

import (
	"context"
	"net/http"
)

//cactus:controller
type Admin struct{ calls int }

//cactus:function
func (a *Admin) Count(context.Context) (int, error) { a.calls++; return a.calls, nil }

//cactus:function
func (Admin) Web(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }

func Count() {}
`)},
	}
	lines, _ := runSource(t, files, "Admin.Count", `{"id":"1"}`, `{"id":"2"}`)
	if lines[1]["payload"] != 1.0 || lines[2]["payload"] != 1.0 {
		t.Errorf("every call has its own value of the type: %v", lines)
	}
	lines, _ = runSource(t, files, "Admin.Web", `{"id":"1","http":{"method":"GET","path":"/","raw":true}}`)
	if lines[1]["status"] != 204.0 {
		t.Errorf("%v", lines)
	}
}

func TestWorkflowNeedsTheModule(t *testing.T) {
	spec := lookup.Spec{Name: "Flow", File: "a.go", Workflow: &lookup.Workflow{Code: true}}
	files := fstest.MapFS{
		"go.mod": {Data: []byte("module example.com/app\n\ngo 1.25\n")},
		"a.go":   {Data: []byte("package a\n\nimport \"context\"\n\nfunc Flow(context.Context) (int, error) { return 0, nil }\n")},
	}
	rt := discovery.RuntimeSpec{Language: "go", Version: "1.25", ID: "go1.25"}
	if _, err := (golang.Adapter{}).Render(factory.Input{Source: files, Runtime: rt, Spec: spec}); err == nil || !strings.Contains(err.Error(), "go get github.com/qerdinger/cactuskit/go") {
		t.Errorf("err = %v", err)
	}
	files["go.mod"].Data = append(files["go.mod"].Data, "\nrequire (\n\tgithub.com/qerdinger/cactuskit/go v0.1.0\n)\n"...)
	if _, err := (golang.Adapter{}).Render(factory.Input{Source: files, Runtime: rt, Spec: spec}); err != nil {
		t.Error(err)
	}
}

func TestShimSuite(t *testing.T) {
	const gomod = "module example.com/app\n\ngo 1.25\n"
	files := fstest.MapFS{"go.mod": {Data: []byte(gomod)}, "app/app.go": {Data: []byte(suite)}}
	shimtest.Run(t, func(t *testing.T, function string) *exec.Cmd {
		if function == "job" || function == "flow" {
			files := fstest.MapFS{
				"go.mod":      {Data: []byte(gomod + "\nrequire github.com/qerdinger/cactuskit/go v0.0.0\n\nreplace github.com/qerdinger/cactuskit/go => " + kitPath(t) + "\n")},
				"app/runs.go": {Data: []byte(suiteWithKit)},
			}
			return exec.Command(compile(t, files, strings.ToUpper(function[:1])+function[1:]))
		}
		return exec.Command(compile(t, files, strings.ToUpper(function[:1])+function[1:]))
	})
}
