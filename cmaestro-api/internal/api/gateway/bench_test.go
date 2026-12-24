package gateway

import (
	"cmaestro-api/internal/ingest"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/go-chi/chi/v5"
)

type oneRelease struct{ release catalog.Release }

func (o oneRelease) Lookup(context.Context, crn.CRN, string) (catalog.Alias, catalog.Release, error) {
	return catalog.Alias{Name: "prod", Kind: catalog.AliasEnv}, o.release, nil
}

type someTargets []endpoint.Target

func (s someTargets) Targets(context.Context, catalog.Release) ([]endpoint.Target, error) {
	return s, nil
}

// realInvoker runs functions written in Python with the real shim, as local
// processes: everything of a call except the container.
func realInvoker(tb testing.TB, code string, specs ...lookup.Spec) *invoke.Invoker {
	tb.Helper()
	dir := tb.TempDir()
	shim, err := os.ReadFile("../../../../build/factory/python/shim.py")
	if err != nil {
		tb.Fatal(err)
	}
	for name, data := range map[string][]byte{"shim.py": shim, "app.py": []byte(code)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	var targets someTargets
	for _, s := range specs {
		targets = append(targets, endpoint.Target{Version: crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion), Spec: s})
	}
	pool := &sandbox.Pool{Provider: sandbox.ProcessProvider{}}
	tb.Cleanup(pool.Close)
	return &invoke.Invoker{
		Aliases: oneRelease{catalog.Release{ID: crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion)}}, Versions: targets, Runner: pool,
		Launch: func(t endpoint.Target, _ []string) (string, sandbox.LaunchSpec) {
			env := append(os.Environ(), "CACTUS_TARGET=app:"+t.Spec.Name, "PYTHONDONTWRITEBYTECODE=1")
			if kit := os.Getenv("CACTUSKIT_PYTHON"); kit != "" {
				env = append(env, "PYTHONPATH="+kit)
			}
			return t.Version.String(), sandbox.LaunchSpec{Name: t.Spec.Name, Cmd: []string{"python3", "shim.py"}, Dir: dir, Env: env}
		},
	}
}

func httpSpec(name, method string) lookup.Spec {
	return lookup.Spec{Name: name, Entries: []lookup.Binding{{Kind: "http", Params: map[string]string{"method": method, "path": "/"}}}}
}

// BenchmarkCall is a plain call on a warm instance. New features must not make
// it slower.
func BenchmarkCall(b *testing.B) {
	inv := realInvoker(b, "def echo(x=None):\n    return {'x': x}\n", httpSpec("echo", "ANY"))
	r := chi.NewRouter()
	(&Handler{Invoker: inv}).Register(r)
	url := "/run/" + ingest.ProjectCRN(project).ID.String() + "/prod/echo"
	for name, body := range map[string]string{"tiny": `{"x":"a"}`, "64KiB": `{"x":"` + strings.Repeat("a", 64<<10) + `"}`} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest("POST", url, strings.NewReader(body)))
				if w.Code != 200 {
					b.Fatal(w.Code, w.Body)
				}
			}
		})
	}
}
