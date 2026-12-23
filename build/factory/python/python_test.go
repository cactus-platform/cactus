package python

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	"github.com/cactus-platform/cactus/build/lookup"
)

func input() factory.Input {
	return factory.Input{
		Source: fstest.MapFS{
			"requirements.txt":      {Data: []byte("requests==2.32.0")},
			"pkg/orders.py":         {Data: []byte("class Orders:\n    def create(self, order): return {'ok': order}\n")},
			".git/config":           {Data: []byte("secret")},
			"pkg/__pycache__/x.pyc": {Data: []byte("x")},
		},
		Runtime: discovery.RuntimeSpec{Language: "python", Version: "3.12", ID: "python3.12", Manifest: "requirements.txt", Root: "."},
		Spec:    lookup.Spec{Name: "Orders.create", Controller: "Orders", File: "pkg/orders.py"},
	}
}

func TestRender(t *testing.T) {
	bc, err := Adapter{}.Render(input())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"FROM localhost:5001/cmaestro-python:3.12",
		`CACTUS_TARGET="pkg.orders:Orders.create"`,
		`RUN ["python3.12", "-m", "pip"`,
		`CMD ["/cactus/shim.py"]`,
	} {
		if !strings.Contains(bc.Dockerfile, want) {
			t.Errorf("Dockerfile missing %q:\n%s", want, bc.Dockerfile)
		}
	}
	paths := map[string]string{}
	for _, f := range bc.Files {
		paths[f.Path] = string(f.Data)
	}
	if _, ok := paths["app/pkg/orders.py"]; !ok {
		t.Fatalf("code not copied: %v", paths)
	}
	for p := range paths {
		if strings.Contains(p, ".git") || strings.Contains(p, "__pycache__") {
			t.Errorf("must skip %s", p)
		}
	}
	if r := paths["requirements.txt"]; !strings.Contains(r, "requests==2.32.0") || !strings.Contains(r, "\ncactuskit>=0.5,<1\n") {
		t.Fatalf("requirements: %q", r)
	}
}

func TestRenderDeterministicAndSensitive(t *testing.T) {
	a, _ := Adapter{}.Render(input())
	b, _ := Adapter{}.Render(input())
	if a.Hash != b.Hash {
		t.Fatal("render must be deterministic")
	}
	in := input()
	in.Source.(fstest.MapFS)["pkg/orders.py"].Data = []byte("changed")
	c, _ := Adapter{}.Render(in)
	if c.Hash == a.Hash {
		t.Fatal("hash must change with source")
	}
}

func TestRequirementsKeepsExistingCactuskit(t *testing.T) {
	in := input()
	in.Source.(fstest.MapFS)["requirements.txt"] = &fstest.MapFile{Data: []byte("cactuskit==0.3.0\n")}
	bc, _ := Adapter{}.Render(in)
	for _, f := range bc.Files {
		if f.Path == "requirements.txt" && strings.Count(string(f.Data), "cactuskit") != 1 {
			t.Fatalf("cactuskit duplicated: %q", f.Data)
		}
	}
}

func TestUnsupportedManifest(t *testing.T) {
	in := input()
	in.Runtime.Manifest = "pyproject.toml"
	if _, err := (Adapter{}).Render(in); err == nil {
		t.Fatal("pyproject must be rejected for now")
	}
}

func TestTarget(t *testing.T) {
	cases := map[string]lookup.Spec{
		"app:ping":            {File: "app.py", Name: "ping"},
		"a.b.c:Orders.create": {File: "a/b/c.py", Name: "Orders.create"},
		"a.b:fn":              {File: "a/b/__init__.py", Name: "fn"},
	}
	for want, s := range cases {
		if got := Target(s); got != want {
			t.Errorf("Target = %q, want %q", got, want)
		}
	}
}

// The shim must run a real function end to end over the wire protocol.
func TestShimProtocol(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "shim.py"), shim, 0o600)
	os.WriteFile(filepath.Join(dir, "mod.py"), []byte("class C:\n  def m(self, x): return {'x': x}\n  def boom(self, **kw): raise ValueError('secret detail')\n"), 0o600)

	run := func(target, debug, event string) (ready map[string]any, res map[string]any) {
		cmd := exec.Command("python3", "shim.py")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CACTUS_TARGET="+target, "CACTUS_DEBUG="+debug, "PYTHONPATH="+dir)
		in, _ := cmd.StdinPipe()
		out, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(out)
		sc.Scan()
		json.Unmarshal(sc.Bytes(), &ready)
		in.Write([]byte(event + "\n"))
		sc.Scan()
		json.Unmarshal(sc.Bytes(), &res)
		in.Close()
		cmd.Wait()
		return
	}

	ready, res := run("mod:C.m", "0", `{"id":"1","payload":{"x":5}}`)
	if ready["ready"] != true || res["status"].(float64) != 200 || res["payload"].(map[string]any)["x"].(float64) != 5 {
		t.Fatalf("ready=%v res=%v", ready, res)
	}
	_, res = run("mod:C.boom", "0", `{"id":"1","payload":{}}`)
	if res["status"].(float64) != 500 || strings.Contains(sprint(res), "secret detail") {
		t.Fatalf("error must be sanitized without debug: %v", res)
	}
	_, res = run("mod:C.boom", "0", `{"id":"1","payload":{},"debug":true}`)
	if !strings.Contains(sprint(res), "secret detail") {
		t.Fatalf("per-event debug must expose the error: %v", res)
	}
	_, res = run("mod:C.boom", "1", `{"id":"1","payload":{}}`)
	if !strings.Contains(sprint(res), "secret detail") {
		t.Fatalf("debug must expose the error: %v", res)
	}
}

func sprint(v any) string { b, _ := json.Marshal(v); return string(b) }
