package pipeline

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os/exec"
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
