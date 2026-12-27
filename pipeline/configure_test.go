package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/access"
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

const access1 = `
from cactuskit import cactuize

@cactuize(network="isolated", warm=0, visibility="private", scopes=["cactus.v1.project.get"],
          attributes={"tools.v1": {"on": True, "title": "code"}})
def coded(): return {}

@cactuize()
def plain(): return {}
`

func TestPrecedence(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	p := newPipeline(imagebuild.Idempotent{Index: memIndex{}, Next: &fakeBuilder{}})
	p.ProjectID = func(_ context.Context, name string) (string, error) {
		if name == "shop" {
			return "shop-id", nil
		}
		return "", errors.New("no project named " + name)
	}
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	run := func(yaml string) (Outcome, error) {
		return p.Process(context.Background(), project, "shop", zipOf(t, map[string]string{"cactus.yaml": yaml, "src/app.py": access1}))
	}
	const root = "source: { root: src }\n"
	show := func(b Built) string {
		s := b.Spec
		return fmt.Sprintf("%s %d %v %v %v", s.Network, s.Warm, s.Visibility, s.Scopes, s.Attributes)
	}

	cases := []struct {
		name, yaml, coded, plain string
	}{
		{"nothing in the file", "",
			"isolated 0 [private] [cactus.v1.project.get] map[tools:map[v1:map[on:true title:code]]]",
			"isolated 0 [] [] map[]"},
		{"the file fills in", "defaults: { network: full, warm: 1, visibility: project }\nfunctions: { plain: { warm: 2, visibility: [project, shop/*], scopes: cactus.role.viewer@shop, attributes: { tools.v1.on: true } } }\n",
			"isolated 0 [private] [cactus.v1.project.get] map[tools:map[v1:map[on:true title:code]]]",
			"full 2 [project shop-id/*/*] [cactus.role.viewer@shop-id/*/*] map[tools:map[v1:map[on:true]]]"},
		{"a function overrides", "defaults: { network: full }\nfunctions: { coded: { precedence: override, warm: 3, scopes: [], attributes: { tools.v1: { title: file, on: null } } } }\n",
			"isolated 3 [private] [] map[tools:map[v1:map[title:file]]]",
			"full 0 [] [] map[]"},
		{"defaults override", "defaults: { precedence: override, visibility: public, warm: 1 }\nfunctions: { plain: { warm: 5 } }\n",
			"isolated 1 [public] [cactus.v1.project.get] map[tools:map[v1:map[on:true title:code]]]",
			"isolated 1 [public] [] map[]"},
		{"a function overrides defaults that override", "defaults: { precedence: override, warm: 1 }\nfunctions: { coded: { precedence: override, warm: 0 } }\n",
			"isolated 0 [private] [cactus.v1.project.get] map[tools:map[v1:map[on:true title:code]]]",
			"isolated 1 [] [] map[]"},
	}
	hashes := map[string]string{}
	for _, c := range cases {
		out, err := run(root + c.yaml)
		if err != nil {
			t.Fatal(c.name, err, out.Diagnostics)
		}
		if got := show(out.Functions[0]); got != c.coded {
			t.Errorf("%s: coded\n got %s\nwant %s", c.name, got, c.coded)
		}
		if got := show(out.Functions[1]); got != c.plain {
			t.Errorf("%s: plain\n got %s\nwant %s", c.name, got, c.plain)
		}
		// However the settings came about, the same ones are the same version.
		hash := out.Functions[0].ContentHash
		if other, seen := hashes[c.coded]; seen && other != hash {
			t.Errorf("%s: a new version with the settings of an earlier one", c.name)
		}
		for settings, other := range hashes {
			if other == hash && settings != c.coded {
				t.Errorf("%s would share a version with other settings: %s", c.name, settings)
			}
		}
		hashes[c.coded] = hash
	}

	out, _ := run(root + cases[3].yaml)
	if all := strings.Join(out.Diagnostics, "\n"); !strings.Contains(all, "defaults.visibility overrides the code of coded: [public] instead of [private]") {
		t.Errorf("an override must be reported: %s", all)
	}

	for want, yaml := range map[string]string{
		"CFG125":                "defaults: { precedence: always }",
		"CFG133":                "defaults: { attributes: { a.b: 1, a: { b: 2 } } }",
		"CFG134":                "functions: { plain: { visibility: privat } }",
		"CFG135":                "functions: { plain: { scopes: [cactus.v1.project.fly] } }",
		"no project named gone": "functions: { plain: { visibility: gone/* } }",
		"no project named lost": "functions: { plain: { scopes: [cactus.v1.project.get@lost] } }",
		"an empty list":         "functions: { plain: { visibility: [] } }",
	} {
		out, err := run(root + yaml + "\n")
		if all := strings.Join(out.Diagnostics, "\n"); !errors.Is(err, ErrInvalid) || !strings.Contains(all, want) {
			t.Errorf("%s: %v %s", want, err, all)
		}
	}
	if out, err := run(root + "functions: { plain: { visibility: '**/prod' } }\n"); err != nil || !strings.Contains(strings.Join(out.Diagnostics, "\n"), "CFG136") {
		t.Errorf("opening to every project deserves a warning: %v %v", err, out.Diagnostics)
	}
}

func TestAScopeBeyondTheLimitIsAWarning(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	p := newPipeline(imagebuild.Idempotent{Index: memIndex{}, Next: &fakeBuilder{}})
	other := crn.NewUUID().String()
	p.ProjectID = func(context.Context, string) (string, error) { return other, nil }
	p.Limit = func(_ context.Context, project string) ([]access.Grant, error) {
		return access.DefaultLimit(project), nil
	}
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)
	for scopes, want := range map[string]string{
		"[cactus.role.owner, cactus.v1.function.invoke@*]": "",
		"cactus.v1.project.get@shop":                       "asks for cactus.v1.project.get@shop, which",
		"cactus.role.owner@*":                              "and 15 more",
	} {
		out, err := p.Process(context.Background(), project, "shop", zipOf(t, map[string]string{
			"cactus.yaml": "source: { root: src }\nfunctions: { plain: { scopes: " + yamlList(scopes) + " } }\n", "src/app.py": access1}))
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(out.Diagnostics, "\n")
		if strings.Contains(all, "CFG137") != (want != "") || !strings.Contains(all, want) {
			t.Errorf("%s: %s", scopes, all)
		}
	}
}

func yamlList(s string) string {
	if strings.HasPrefix(s, "[") {
		return `["` + strings.Join(strings.Split(strings.Trim(s, "[]"), ", "), `", "`) + `"]`
	}
	return `"` + s + `"`
}

func TestCacheDeclarations(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	p := newPipeline(&fakeBuilder{})
	run := func(options, yaml string) (Outcome, string) {
		out, _ := p.Process(context.Background(), crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject), "shop", zipOf(t, map[string]string{
			"cactus.yaml": yaml, "app.py": "from cactuskit import cactuize, ApiMethod\n@cactuize(" + options + ")\ndef f(): return {}\n",
		}))
		return out, strings.Join(out.Diagnostics, "\n")
	}
	for _, c := range [][3]string{
		{`cache="soon"`, "", "CFG142] cache of f: \"soon\" is not a duration"},
		{`cache="5m", method=ApiMethod.POST`, "", "no such route"},
		{`cache="5m", auth=check`, "", "auth and middlewares would not run"},
		{`cache="5m", middlewares=[check]`, "", "auth and middlewares would not run"},
		{`cache="5m", vary="a b"`, "", "not the name of a header"},
		{`vary="a"`, "", "without cache"},
		{`auth=check`, "functions: { f: { cache: 5m } }", "CFG142"},
		{`auth=check`, "defaults: { cache: 5m }", "warning [CFG143]"},
	} {
		if _, all := run(c[0], c[1]); !strings.Contains(all, c[2]) {
			t.Errorf("%s with %q: no %q in %q", c[0], c[1], c[2], all)
		}
	}
	for _, c := range [][4]string{
		{`cache="5m", vary=["X-B", "a", "a"]`, "", "5m", "[a x-b]"},
		{``, "defaults: { cache: 1m, vary: accept }", "1m", "[accept]"},
		{`cache="5m"`, "functions: { f: { cache: 0s, precedence: override } }", "", "[]"},
	} {
		out, all := run(c[0], c[1])
		if len(out.Functions) != 1 || out.Functions[0].Spec.Cache != c[2] || fmt.Sprint(out.Functions[0].Spec.Vary) != c[3] {
			t.Errorf("%s with %q: %+v %s", c[0], c[1], out.Functions, all)
		}
	}
}

func TestSocketDeclarations(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	p := newPipeline(&fakeBuilder{})
	for options, want := range map[string]string{
		`stateful=True`: "CFG144] f: stateful is for WebSockets",
		`entries=[websocket("/"), http("GET", "/")]`:                                "CFG144] f: a WebSocket function has no other entries",
		`protocol=ApiProtocol.WS, middlewares=[check]`:                              "CFG144] f: middlewares",
		`protocol=ApiProtocol.WS, cache="5m"`:                                       "CFG142",
		`protocol=ApiProtocol.WS, stateful=True, resources=Resources(timeout="1h")`: "",
	} {
		out, _ := p.Process(context.Background(), crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject), "shop", zipOf(t, map[string]string{
			"app.py": "from cactuskit import *\n@cactuize(" + options + ")\ndef f(event): return {}\n",
		}))
		all := strings.Join(out.Diagnostics, "\n")
		if want == "" && strings.Contains(all, "error") || !strings.Contains(all, want) {
			t.Errorf("%s: no %q in %q", options, want, all)
		}
	}
}

func TestMethodMoreVisibleThanItsClass(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	out, err := newPipeline(&fakeBuilder{}).Process(context.Background(), crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject), "shop", zipOf(t, map[string]string{"app.py": `
@cactuize(visibility="private")
class Admin:
    @cactuize()
    def closed(self): ...

    @cactuize(visibility="public")
    def open(self): ...
`}))
	if err != nil {
		t.Fatal(err, out.Diagnostics)
	}
	if len(out.Diagnostics) != 1 || !strings.Contains(out.Diagnostics[0], "warning [CFG138] Admin.open is public, and its class is private") {
		t.Errorf("%v", out.Diagnostics)
	}
	for _, f := range out.Functions {
		if f.Spec.Name == "Admin.closed" && !slices.Equal(f.Spec.Visibility, []string{"private"}) {
			t.Errorf("a method must not be opened by saying nothing: %v", f.Spec.Visibility)
		}
	}
}
