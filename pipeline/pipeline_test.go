package pipeline

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	fpy "github.com/cactus-platform/cactus/build/factory/python"
	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/lookup/pyanalyzer"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/source/change"
)

type blobs map[string][]byte

func (b blobs) Put(_ context.Context, k string, d []byte) error { b[k] = d; return nil }

type changes []change.Change

func (c *changes) Find(_ context.Context, p crn.CRN, h string) (change.Change, error) {
	for _, x := range *c {
		if x.Project == p && x.Hash == h {
			return x, nil
		}
	}
	return change.Change{}, change.ErrNotFound
}
func (c *changes) Save(_ context.Context, x change.Change) error { *c = append(*c, x); return nil }

type fakeBuilder struct{ n int }

func (f *fakeBuilder) Build(_ context.Context, r imagebuild.Request) (imagebuild.Result, error) {
	f.n++
	return imagebuild.Result{Image: r.Repository + ":" + imagebuild.Tag(r.Context.Hash), Digest: "sha256:" + r.Context.Hash}, nil
}

type memIndex map[string]string

func (m memIndex) Find(_ context.Context, repo, h string) (string, error) {
	if d, ok := m[repo+h]; ok {
		return d, nil
	}
	return "", imagebuild.ErrNotFound
}
func (m memIndex) Save(_ context.Context, repo, h, d string) error { m[repo+h] = d; return nil }

func zipOf(t *testing.T, files map[string]string) *change.ZipSource {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, b := range files {
		w, _ := zw.Create(n)
		w.Write([]byte(b))
	}
	zw.Close()
	z, err := change.NewZipSource(&buf)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func newPipeline(b imagebuild.Builder) Pipeline {
	return Pipeline{
		Recorder:  change.Recorder{Blobs: blobs{}, Index: &changes{}},
		Discovery: discovery.Runtime{Detectors: []discovery.Detector{discovery.Go{}, discovery.Python{}}},
		Lookup:    lookup.New(pyanalyzer.Analyzer{}),
		Factory:   factory.New(fpy.Adapter{}),
		Builder:   b,
		Repository: func(_ crn.CRN, project, fn string) string {
			return "localhost:5001/" + project + "/" + fn
		},
	}
}

const app = `
from cactuskit import cactuize, cactuize_controller, http

@cactuize_controller(prefix="orders")
class Orders:
    @cactuize(entries=[http("POST", "/")])
    def create(self, order): return {}

@cactuize
def ping(): return "pong"
`

func TestProcessZip(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	fb := &fakeBuilder{}
	p := newPipeline(imagebuild.Idempotent{Index: memIndex{}, Next: fb})
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	src := zipOf(t, map[string]string{
		"cactus.yaml": "project: shop\n", "app.py": app, "requirements.txt": "requests\n",
	})

	out, err := p.Process(context.Background(), project, "shop", src)
	if err != nil {
		t.Fatal(err)
	}
	if out.Runtime.ID != "python3.12" || len(out.Functions) != 2 || fb.n != 2 {
		t.Fatalf("outcome: %+v builds=%d", out.Runtime, fb.n)
	}
	names := map[string]string{}
	for _, f := range out.Functions {
		names[f.Spec.Name] = f.Image
	}
	if names["Orders.create"] == "" || names["ping"] == "" {
		t.Fatalf("functions: %v", names)
	}
	if got := out.Functions[0].Image; got[:len("localhost:5001/shop/")] != "localhost:5001/shop/" {
		t.Fatalf("image repo: %s", got)
	}

	// Same upload again: same Change, no new builds.
	out2, err := p.Process(context.Background(), project, "shop", src)
	if err != nil {
		t.Fatal(err)
	}
	if out2.Change.ID != out.Change.ID || fb.n != 2 {
		t.Fatalf("re-upload must be idempotent: builds=%d", fb.n)
	}
	for _, f := range out2.Functions {
		if !f.Reused {
			t.Fatalf("%s should be reused", f.Spec.Name)
		}
	}
}

func TestProcessInvalidConfigBlocks(t *testing.T) {
	fb := &fakeBuilder{}
	p := newPipeline(fb)
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	src := zipOf(t, map[string]string{"cactus.yaml": "routing: { mode: wat }\n", "app.py": app})
	out, err := p.Process(context.Background(), project, "shop", src)
	if !errors.Is(err, ErrInvalid) || fb.n != 0 || len(out.Diagnostics) == 0 {
		t.Fatalf("err=%v builds=%d diags=%v", err, fb.n, out.Diagnostics)
	}
}

func TestProcessSettings(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	p := newPipeline(&fakeBuilder{})
	p.Settings = func(_ context.Context, project string, file map[string]string) (map[string]string, []string, error) {
		if file["call.timeout"] == "2h" {
			return map[string]string{"call.timeout": "too long"}, nil, nil
		}
		return nil, []string{"replaced"}, nil
	}
	run := func(value string) (string, error) {
		out, err := p.Process(context.Background(), crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject), "shop", zipOf(t, map[string]string{
			"app.py": app, "requirements.txt": "", "cactus.yaml": "project: shop\nsettings:\n  call.timeout: " + value + "\n",
		}))
		return strings.Join(out.Diagnostics, "\n"), err
	}
	if all, err := run("2h"); err == nil || !strings.Contains(all, "[CFG140] settings: too long") || !strings.Contains(all, "ln. 3") {
		t.Errorf("a wrong setting must block, with its line: %v\n%s", err, all)
	}
	if all, err := run("2m"); err != nil || !strings.Contains(all, "[CFG141] settings: replaced") {
		t.Errorf("%v\n%s", err, all)
	}
}

func TestProcessSyntaxErrorBlocks(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	fb := &fakeBuilder{}
	p := newPipeline(fb)
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	src := zipOf(t, map[string]string{"app.py": "def (:\n"})
	_, err := p.Process(context.Background(), project, "shop", src)
	if !errors.Is(err, ErrInvalid) || fb.n != 0 {
		t.Fatalf("err=%v builds=%d", err, fb.n)
	}
}

// A function that nothing can start must not look deployed.
func TestProcessUnsupportedTriggerBlocks(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	fb := &fakeBuilder{}
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	src := zipOf(t, map[string]string{"app.py": "from cactuskit import *\n\n@cactuize(entries=[kafka(\"orders\")])\ndef listen(): ...\n"})
	out, err := newPipeline(fb).Process(context.Background(), project, "shop", src)
	all := strings.Join(out.Diagnostics, "\n")
	if !errors.Is(err, ErrInvalid) || fb.n != 0 || !strings.Contains(all, "app.py: ln. 4: error [TRG102] listen: kafka triggers are not supported yet") {
		t.Fatalf("err=%v builds=%d\n%s", err, fb.n, all)
	}
}

func TestQueuedFunctions(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	const code = "@cactuize(triggers=[cron(\"@daily\")])\ndef clean(): ...\n\n@cactuize(triggers=[queue(\"mail\")], visibility=\"project\")\ndef send(to): ...\n"
	p := newPipeline(&fakeBuilder{})
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	out, err := p.Process(context.Background(), project, "shop", zipOf(t, map[string]string{"app.py": code}))
	if all := strings.Join(out.Diagnostics, "\n"); !errors.Is(err, ErrInvalid) || strings.Count(all, "[TRG107]") != 2 {
		t.Fatalf("without a scheduler: %v\n%s", err, all)
	}
	p.Scheduler = true
	out, err = p.Process(context.Background(), project, "shop", zipOf(t, map[string]string{"app.py": code}))
	if err != nil || len(out.Diagnostics) > 0 {
		t.Fatal(err, out.Diagnostics)
	}
	if a, b := out.Functions[0].Spec.Visibility, out.Functions[1].Spec.Visibility; len(a) != 1 || a[0] != "private" || b[0] != "project" {
		t.Errorf("private unless it says otherwise: %v %v", a, b)
	}
}

// contexts remembers what was built, by repository.
type contexts struct {
	built map[string][]string
	n     int
}

func (c *contexts) Build(_ context.Context, r imagebuild.Request) (imagebuild.Result, error) {
	var files []string
	for _, f := range r.Context.Files {
		if name, ok := strings.CutPrefix(f.Path, "app/"); ok {
			files = append(files, name)
		}
	}
	c.n++
	c.built[r.Repository[strings.LastIndex(r.Repository, "/")+1:]] = files
	return imagebuild.Result{Image: r.Repository + ":" + imagebuild.Tag(r.Context.Hash), Digest: fmt.Sprintf("sha256:%d", c.n)}, nil
}

func (c *contexts) take() string {
	names := slices.Sorted(maps.Keys(c.built))
	clear(c.built)
	return strings.Join(names, " ")
}

func TestOnlyWhatChanged(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	b := &contexts{built: map[string][]string{}}
	p := newPipeline(imagebuild.Idempotent{Index: memIndex{}, Next: b})
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	files := map[string]string{
		"cactus.yaml": "project: shop\n", "requirements.txt": "requests\n", "prices.json": "{}",
		"orders.py": "import shared\n\n@cactuize()\ndef create(): ...\n\n@cactuize()\ndef get(): ...\n",
		"users.py":  "@cactuize()\ndef login(): ...\n",
		"shared.py": "", "unused.py": "",
	}
	last := map[string]string{}
	deploy := func(opts ...Option) (string, []string) {
		t.Helper()
		out, err := p.Process(context.Background(), project, "shop", zipOf(t, files), opts...)
		if err != nil {
			t.Fatal(err, out.Diagnostics)
		}
		var versions []string
		for _, f := range out.Functions {
			if last[f.Spec.Name] != f.ContentHash {
				versions = append(versions, f.Spec.Name)
			}
			last[f.Spec.Name] = f.ContentHash
		}
		slices.Sort(versions)
		return strings.Join(versions, " "), out.Diagnostics
	}

	deploy()
	if got := b.built["login"]; !slices.Equal(got, []string{"prices.json", "requirements.txt", "users.py"}) {
		t.Errorf("an image has the files of its signature and no others: %v", got)
	}
	b.take()
	for _, step := range []struct{ file, text, versions, built string }{
		{"users.py", "@cactuize()\ndef login(): return 1\n", "login", "login"},
		{"shared.py", "X = 1\n", "create get", "create get"},
		{"unused.py", "X = 1\n", "", ""},
		{"prices.json", "[]", "create get login", "create get login"},
		{"requirements.txt", "requests\nhttpx\n", "create get login", "create get login"},
		{"cactus.yaml", "functions: { login: { warm: 1 } }\n", "login", ""},
		{"cactus.yaml", "source: { include: [unused.py] }\nfunctions: { login: { warm: 1 } }\n", "create get login", "create get login"},
		{"unused.py", "X = 2\n", "create get login", "create get login"},
	} {
		files[step.file] = step.text
		versions, diags := deploy()
		if built := b.take(); versions != step.versions || built != step.built {
			t.Errorf("%s: new versions %q, built %q; want %q and %q", step.file, versions, built, step.versions, step.built)
		}
		if len(diags) > 0 {
			t.Errorf("%s: %v", step.file, diags)
		}
	}

	files["shared.py"] = "import importlib\n"
	_, diags := deploy()
	if len(diags) != 1 || !strings.Contains(diags[0], "shared.py: warning [SRC101] line 1 uses importlib, so any change of the project rebuilds create, get") {
		t.Errorf("%v", diags)
	}
	b.take()
	files["other.py"] = ""
	if versions, _ := deploy(); versions != "create get" {
		t.Errorf("when in doubt, everything counts: %q", versions)
	}
	b.take()

	if versions, _ := deploy(Rebuild()); versions != "create get login" || b.take() != "create get login" {
		t.Errorf("rebuild: %q", versions)
	}
	if versions, _ := deploy(); versions != "" || b.take() != "" {
		t.Errorf("the rebuilt images stay: %q", versions)
	}
}

func TestWorkflows(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	files := map[string]string{
		"cactus.yaml":          "defaults:\n  cache: 5m\n  warm: 2\n",
		"app.py":               "from cactuskit import cactuize, chain, cron\n@cactuize(method='POST')\ndef charge(id=0): ...\nnightly = chain(charge, triggers=[cron('@daily')])\n",
		"workflows/order.yaml": "triggers: [{http: POST /}]\nsteps: {pay: {call: charge}}\n",
	}
	builder := &fakeBuilder{}
	p := newPipeline(builder)
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	if _, err := p.Process(t.Context(), project, "shop", zipOf(t, files)); !errors.Is(err, ErrInvalid) {
		t.Fatal("without a scheduler nothing would run it", err)
	}
	p.Scheduler = true
	out, err := p.Process(t.Context(), project, "shop", zipOf(t, files))
	if err != nil {
		t.Fatal(err, out.Diagnostics)
	}
	if len(out.Functions) != 3 || builder.n != 1 {
		t.Fatalf("only the function has an image: %d, %+v", builder.n, out.Functions)
	}
	first := map[string]Built{}
	for _, f := range out.Functions {
		first[f.Spec.Name] = f
	}
	if w := first["nightly"].Spec; w.Warm != 0 || w.Cache != "" || !slices.Equal(w.Visibility, []string{"private"}) {
		t.Errorf("%+v", w)
	}
	files["workflows/order.yaml"] += "output: 1\n"
	out, err = p.Process(t.Context(), project, "shop", zipOf(t, files))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Functions {
		if changed := f.ContentHash != first[f.Spec.Name].ContentHash; changed != (f.Spec.Name == "order") {
			t.Errorf("%s changed: %v", f.Spec.Name, changed)
		}
	}
}
