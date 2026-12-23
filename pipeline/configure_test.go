package pipeline

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/id/crn"
)

const configured = `
from cactuskit import cactuize, Resources

@cactuize(warm=3, resources=Resources(memory="1Gi"))
def coded(): return {}

@cactuize()
def plain(): return {}
`

func TestFunctionSettingsOfConfigFile(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	fb := &fakeBuilder{}
	p := newPipeline(imagebuild.Idempotent{Index: memIndex{}, Next: fb})
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	run := func(yaml string) (Outcome, error) {
		return p.Process(context.Background(), project, "shop", zipOf(t, map[string]string{"cactus.yaml": yaml, "src/app.py": configured}))
	}

	const base = "source: { root: src }\ndefaults: { warm: 1, resources: { memory: 256Mi, timeout: 5s } }\n"
	out, err := run(base + "functions:\n  coded: { warm: 9 }\n  plain: { warm: 2 }\n  gone: { warm: 1 }\n")
	if err != nil {
		t.Fatal(err, out.Diagnostics)
	}
	coded, plain := out.Functions[0].Spec, out.Functions[1].Spec
	if coded.Warm != 3 || coded.Resources.Memory != "1Gi" || coded.Resources.Timeout != "5s" {
		t.Errorf("code wins, the rest is inherited: %+v", coded)
	}
	if plain.Warm != 2 || plain.Resources.Memory != "256Mi" {
		t.Errorf("function settings win over defaults: %+v", plain)
	}
	if len(out.Diagnostics) != 1 || !strings.Contains(out.Diagnostics[0], "CFG131") {
		t.Errorf("an unknown function deserves a warning: %v", out.Diagnostics)
	}

	// cactus.yaml is outside the source root here: a new setting makes a new
	// version, from the same image.
	again, err := run(base + "functions:\n  plain: { warm: 4 }\n")
	if err != nil {
		t.Fatal(err)
	}
	if again.Functions[1].ContentHash == out.Functions[1].ContentHash || !again.Functions[1].Reused || fb.n != 2 {
		t.Errorf("hash must change without a build: %+v builds=%d", again.Functions[1], fb.n)
	}

	out, err = run("source: { root: src }\nfunctions:\n  plain: { middlewares: [Auth.verify] }\n")
	if !errors.Is(err, ErrInvalid) || !strings.Contains(strings.Join(out.Diagnostics, "\n"), "cactus.yaml: error [CFG130]") {
		t.Errorf("middlewares that would be skipped must block: %v %v", err, out.Diagnostics)
	}
}
