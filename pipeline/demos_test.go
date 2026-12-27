package pipeline

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	"github.com/cactus-platform/cactus/build/factory/golang"
	"github.com/cactus-platform/cactus/build/factory/node"
	fpy "github.com/cactus-platform/cactus/build/factory/python"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/lookup/goanalyzer"
	"github.com/cactus-platform/cactus/build/lookup/nodeanalyzer"
	"github.com/cactus-platform/cactus/build/lookup/pyanalyzer"
	"github.com/cactus-platform/cactus/id/crn"
)

// Every demo has to deploy, up to the build of its images.
func TestDemos(t *testing.T) {
	for _, tool := range []string{"python3", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	const root = "../sandbox/demo"
	demos, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile(root + "/README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range demos {
		if !d.IsDir() {
			continue
		}
		t.Run(d.Name(), func(t *testing.T) {
			if !strings.Contains(string(readme), "| `"+d.Name()+"` |") {
				t.Error("the README does not list it")
			}
			files, dir := map[string]string{}, os.DirFS(root+"/"+d.Name())
			err := fs.WalkDir(dir, ".", func(p string, e fs.DirEntry, err error) error {
				if e != nil && e.IsDir() && e.Name() == "node_modules" {
					return fs.SkipDir
				}
				if err != nil || e.IsDir() {
					return err
				}
				b, err := fs.ReadFile(dir, p)
				files[p] = string(b)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			p := newPipeline(&fakeBuilder{})
			p.Scheduler = true
			p.Discovery = discovery.Runtime{Detectors: []discovery.Detector{discovery.Go{}, discovery.Python{}, discovery.Node{}}}
			p.Lookup = lookup.New(goanalyzer.Analyzer{}, pyanalyzer.Analyzer{}, nodeanalyzer.Analyzer{})
			p.Factory = factory.New(golang.Adapter{}, fpy.Adapter{}, node.Adapter{})
			out, err := p.Process(context.Background(), crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject), d.Name(), zipOf(t, files))
			if err != nil || len(out.Functions) == 0 || len(out.Diagnostics) > 0 {
				t.Errorf("%v, %d functions\n%s", err, len(out.Functions), strings.Join(out.Diagnostics, "\n"))
			}
		})
	}
}
