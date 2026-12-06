package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/cli/client"
)

type fixture struct {
	srv      *httptest.Server
	uploads  []string // "name|id"
	statuses int
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env := func(v any) { b, _ := json.Marshal(map[string]any{"data": v}); w.Write(b) }
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v1/repositories/":
			r.ParseMultipartForm(1 << 20)
			f.uploads = append(f.uploads, r.FormValue("platform.cactus.repository.name")+"|"+r.FormValue("platform.cactus.repository.id"))
			w.WriteHeader(201)
			env(map[string]any{"status": "pending", "repository": map[string]any{"id": "p-1", "name": "shop"}})
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v1/repositories/"):
			f.statuses++
			env(map[string]any{"id": "p-1", "name": "shop", "status": "ready"})
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/v1/bindings/"):
			env(map[string]string{})
		case strings.HasPrefix(r.URL.Path, "/run/"):
			w.Header().Set("X-Cactus-Invocation-Id", "inv-9")
			if strings.Contains(r.URL.Path, "boom") {
				w.WriteHeader(500)
				fmt.Fprint(w, `{"error":{"code":"handler_error"}}`)
				return
			}
			fmt.Fprintf(w, `{"path":%q,"method":%q}`, r.URL.Path, r.Method)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fixture) run(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	a := &app{out: &out, err: &errb, stdin: strings.NewReader(stdin), getenv: func(string) string { return "" }}
	code := a.run(context.Background(), append([]string{"--api", f.srv.URL}, args...))
	return code, out.String(), errb.String()
}

func projectDir(t *testing.T) string {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "cactus.yaml"), []byte("version: 1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "app.py"), []byte("x=1\n"), 0o644)
	return dir
}

func TestDeployRemembersTheProject(t *testing.T) {
	f := newFixture(t)
	dir := projectDir(t)

	code, out, errb := f.run(t, "", "deploy", dir, "--name", "shop")
	if code != 0 || !strings.Contains(out, "project p-1") || !strings.Contains(out, "status: ready") {
		t.Fatalf("%d\n%s\n%s", code, out, errb)
	}
	if client.ReadProject(dir) != "p-1" {
		t.Fatal("the project id must be remembered")
	}
	if code, _, errb := f.run(t, "", "deploy", dir); code != 0 {
		t.Fatalf("redeploy: %s", errb)
	}
	if len(f.uploads) != 2 || f.uploads[0] != "shop|" || f.uploads[1] != "|p-1" {
		t.Fatalf("the second deploy is a revision of the same project: %v", f.uploads)
	}
	if code, _, _ := f.run(t, "", "deploy", dir, "--wait=false"); code != 0 || f.statuses == 0 {
		t.Fatal("--wait=false must not poll further")
	}
}

func TestStatusNeedsAProject(t *testing.T) {
	f := newFixture(t)
	cwd, _ := os.Getwd()
	defer os.Chdir(cwd)
	os.Chdir(t.TempDir())
	if code, _, errb := f.run(t, "", "status"); code != 2 || !strings.Contains(errb, "no project") {
		t.Fatalf("%d %s", code, errb)
	}
	code, out, _ := f.run(t, "", "status", "--project", "p-1")
	if code != 0 || !strings.Contains(out, "p-1") || !strings.Contains(out, "ready") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestInvoke(t *testing.T) {
	f := newFixture(t)
	code, out, errb := f.run(t, "", "invoke", "--project", "p-1", "prod", "hello")
	if code != 0 || !strings.Contains(out, `"method":"GET"`) || !strings.Contains(out, "/run/p-1/prod/hello") || !strings.Contains(errb, "inv-9") {
		t.Fatalf("%d\n%s\n%s", code, out, errb)
	}
	// flags may follow the positional arguments; --data switches to POST; @- reads stdin
	code, out, _ = f.run(t, `{"a":1}`, "invoke", "prod", "echo", "--project", "p-1", "--data", "@-")
	if code != 0 || !strings.Contains(out, `"method":"POST"`) {
		t.Fatalf("%d %s", code, out)
	}
	if code, _, errb := f.run(t, "", "invoke", "--project", "p-1", "prod", "boom"); code != 1 || !strings.Contains(errb, "500") {
		t.Fatalf("a failing function must fail the command: %d %s", code, errb)
	}
	if code, _, _ := f.run(t, "", "invoke", "--project", "p-1"); code != 2 {
		t.Fatalf("usage: %d", code)
	}
}

func TestBind(t *testing.T) {
	f := newFixture(t)
	code, out, _ := f.run(t, "", "bind", "acme/shop", "--project", "p-1")
	if code != 0 || !strings.Contains(out, "bound p-1 to github:acme/shop") || !strings.Contains(out, "p-1/sync/webhook-secret") {
		t.Fatalf("%d %s", code, out)
	}
	for _, bad := range [][]string{{"bind", "shop", "--project", "p-1"}, {"bind", "--project", "p-1"}, {"bind", "a/b", "c/d", "--project", "p-1"}} {
		if code, _, _ := f.run(t, "", bad...); code != 2 {
			t.Fatalf("%v: %d", bad, code)
		}
	}
}

func TestUnknownCommandAndHelp(t *testing.T) {
	f := newFixture(t)
	if code, _, errb := f.run(t, "", "frobnicate"); code != 2 || !strings.Contains(errb, "unknown command") {
		t.Fatalf("%d %s", code, errb)
	}
	if code, out, _ := f.run(t, "", "help"); code != 0 || !strings.Contains(out, "deploy") {
		t.Fatalf("%d %s", code, out)
	}
	var out, errb bytes.Buffer
	a := &app{out: &out, err: &errb, getenv: func(string) string { return "" }}
	if code := a.run(context.Background(), nil); code != 2 {
		t.Fatalf("no command: %d", code)
	}
}
