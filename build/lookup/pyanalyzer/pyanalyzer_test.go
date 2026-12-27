package pyanalyzer

import (
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/lookup"
)

const orders = `
from cactuskit import cactuize, cactuize_controller, http, graphql, Resources, Optimize, scoped

@cactuize_controller(prefix="orders", middlewares=[auth], isolation="pod", resources=Resources(memory="256Mi"))
class Orders:
    @cactuize(entries=[http("post", "/"), graphql(mutation="createOrder")],
              warm=2,
              resources=Resources(cpu="500m"), network=scoped(functions=["Billing.*"]),
              optimize=Optimize("auto"), renamed_from="Orders.make")
    def create(self, order: dict, dry: bool = False) -> dict:
        return {}

    def helper(self):
        pass

@cactuize
def ping():
    return "pong"

@cactuize(method=ApiMethod.POST, concurrency=10)
def legacy(x): ...
`

func TestAnalyze(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	fsys := fstest.MapFS{"app/orders.py": {Data: []byte(orders)}, "app/notes.txt": {Data: []byte("x")}}
	res, err := Analyzer{}.Analyze(context.Background(), fsys, "app")
	if err != nil {
		t.Fatal(err)
	}
	fns := res.Functions()
	if len(fns) != 3 {
		t.Fatalf("functions = %d, want 3: %+v", len(fns), res)
	}
	byName := map[string]int{}
	for i, f := range fns {
		byName[f.Name] = i
	}
	c := fns[byName["Orders.create"]]
	if c.Prefix != "orders" {
		t.Fatalf("prefix = %q", c.Prefix)
	}
	if c.Controller != "Orders" || len(c.Entries) != 2 || c.Entries[0].Params["method"] != "POST" {
		t.Fatalf("entries: %+v", c.Entries)
	}
	if len(c.Args) != 2 || !c.Args[0].Required || c.Args[1].Required || c.Args[1].Type != "bool" {
		t.Fatalf("args: %+v", c.Args)
	}
	if c.Isolation != "pod" || c.Network != "scoped" || c.Optimize != "auto" || c.Warm != 2 || c.RenamedFrom != "Orders.make" {
		t.Fatalf("config: %+v", c)
	}
	if c.Resources.CPU != "500m" || c.Resources.Memory != "256Mi" {
		t.Fatalf("resources must merge controller defaults: %+v", c.Resources)
	}
	if len(c.Middlewares) != 1 || c.Middlewares[0] != "auth" {
		t.Fatalf("composition: %+v", c)
	}
	p := fns[byName["ping"]]
	if p.Entries[0].Params["method"] != "GET" {
		t.Fatalf("default entry: %+v", p.Entries)
	}
	l := fns[byName["legacy"]]
	if l.Entries[0].Params["method"] != "POST" || l.Resources.MaxConcurrency != 10 {
		t.Fatalf("legacy: %+v", l)
	}
}

func TestSyntaxErrorBecomesDiagnostic(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	res, err := Analyzer{}.Analyze(context.Background(), fstest.MapFS{"a.py": {Data: []byte("def (:\n")}}, ".")
	if err != nil || len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != "PY001" {
		t.Fatalf("got %+v, %v", res, err)
	}
}

func TestMiddlewares(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	const header = "from cactuskit import *\ndef a(r, next): ...\nasync def b(r, next): ...\ndef c(r): ...\nasync def d(r): ...\n"
	analyze := func(src string) (names []string, groups [][]string, auth, code string) {
		t.Helper()
		res, err := Analyzer{}.Analyze(context.Background(), fstest.MapFS{"a.py": {Data: []byte(header + src)}}, ".")
		if err != nil {
			t.Fatal(err)
		}
		var codes []string
		for _, d := range res.Diagnostics {
			codes = append(codes, d.Code)
		}
		f := res.Functions()[0]
		return f.Middlewares, f.MiddlewareGroups, f.Auth, strings.Join(codes, ",")
	}

	names, groups, auth, code := analyze("@cactuize(auth=check, middlewares=[parallel(c, d), 'x', b])\nasync def fn(): ...\n")
	if !reflect.DeepEqual(names, []string{"c", "d", "x", "b"}) || !reflect.DeepEqual(groups, [][]string{{"c", "d"}}) || auth != "check" || code != "" {
		t.Fatalf("%v %v %q %q", names, groups, auth, code)
	}
	names, groups, _, code = analyze("@cactuize_controller(middlewares=[parallel(c)])\nclass C:\n  @cactuize(middlewares=[a])\n  def fn(self): ...\n")
	if !reflect.DeepEqual(names, []string{"c", "a"}) || len(groups) != 1 || code != "" {
		t.Fatalf("controller: %v %v %q", names, groups, code)
	}
	for src, want := range map[string]string{
		"@cactuize(middlewares=[a])\nasync def fn(): ...\n":               "PY003", // sync around an async function
		"@cactuize(middlewares=[a, b])\ndef fn(): ...\n":                  "PY003", // sync around an async middleware
		"@cactuize(middlewares=[a, parallel(d)])\ndef fn(): ...\n":        "PY003",
		"@cactuize(middlewares=[b, parallel(c), a])\ndef fn(): ...\n":     "",
		"@cactuize(middlewares=[parallel(c)])\nasync def fn(): ...\n":     "",
		"@cactuize(middlewares=CHAIN)\ndef fn(): ...\n":                   "PY002",
		"@cactuize(middlewares=[lambda r, n: n(r)])\ndef fn(): ...\n":     "PY002",
		"@cactuize(middlewares=[parallel(parallel(c))])\ndef fn(): ...\n": "PY002",
		"@cactuize(auth=lambda: True)\ndef fn(): ...\n":                   "",
	} {
		if _, _, _, code := analyze(src); code != want {
			t.Errorf("%q: diagnostics %q, want %q", src, code, want)
		}
	}
}

func TestOptionsThatCannotBeRead(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	for options, want := range map[string]string{
		`warm=1+1`:                        "PY005",
		`warm="2"`:                        "PY005",
		`warm=True`:                       "PY005",
		`resources=Resources(memory=MEM)`: "PY005",
		`resources=LIMITS`:                "PY005",
		`entries=[http("GET", PATH)]`:     "PY005",
		`entries=ENTRIES`:                 "PY005",
		`renamed_from=OLD`:                "PY005",
		`**options`:                       "PY005",
		`method=ApiMethod.FETCH`:          "PY005",
		`then=["x"]`:                      "PY004",
		`prefix="x"`:                      "PY004",
		`triggers=[]`:                     "PY005",
		`triggers=[http("GET", "/")], entries=[http("GET", "/")]`: "PY007",
		`triggers=[http("GET", "/")]`:                             "",
		`colour="red"`:                                            "PY004",
		`middleware=check`:                                        "PY004",
		`secrets=make_secrets(), env=ENV`:                         "", // reserved: nothing reads them
		`labels={"a": "b"}`:                                       "PY004",
		`visibility=WHO`:                                          "PY005",
		`visibility=["project", WHO]`:                             "PY005",
		`scopes=[1]`:                                              "PY005",
		`attributes=make()`:                                       "PY005",
		`attributes={"a.v1": {"x": VALUE}}`:                       "PY005",
		`attributes={"a.v1": {"x": None}}`:                        "PY005",
		`attributes={"a.v1": [1]}`:                                "PY005",
		`attributes={**SHARED}`:                                   "PY005",
		`network=scoped(functions=["a"])`:                         "",
		`resources=Resources("500m", memory="1Gi")`:               "",
		`ApiProtocol.HTTP, ApiMethod.POST`:                        "",
		`on_error=[queue("alerts"), refund, "other"], retries=2`:  "",
		`on_success=function("archive")`:                          "",
		`on_error=[http("GET", "/")]`:                             "PY005",
		`on_error=[queue(NAME)]`:                                  "PY005",
		`on_error=make()`:                                         "PY005",
		`retries=-1`:                                              "PY005",
		`triggers=[cron("@daily", timezone=ZONE)]`:                "PY005",
	} {
		src := "from cactuskit import *\n\n@cactuize(" + options + ")\ndef fn(): ...\n"
		res, err := Analyzer{}.Analyze(context.Background(), fstest.MapFS{"a.py": {Data: []byte(src)}}, ".")
		if err != nil {
			t.Fatalf("%s: %v", options, err)
		}
		got := ""
		for _, d := range res.Diagnostics {
			got += d.Code
			if d.Line != 3 || d.File != "a.py" {
				t.Errorf("%s: reported at %s:%d", options, d.File, d.Line)
			}
		}
		if got != want {
			t.Errorf("%s: diagnostics %q, want %q", options, got, want)
		}
		if strings.HasPrefix(options, "ApiProtocol") && res.Functions()[0].Entries[0].Params["method"] != "POST" {
			t.Errorf("a positional method must count: %+v", res.Functions()[0].Entries)
		}
	}
}

func analyze(t *testing.T, files map[string]string) (map[string]lookup.Spec, string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	fsys := fstest.MapFS{}
	for name, text := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(text)}
	}
	res, err := Analyzer{}.Analyze(context.Background(), fsys, ".")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]lookup.Spec{}
	for _, f := range res.Functions() {
		found[f.Name] = f
	}
	var diags []string
	for _, d := range res.Diagnostics {
		diags = append(diags, d.File+" "+d.String())
	}
	return found, strings.Join(diags, "\n")
}

func TestClassWithTheSameDecorator(t *testing.T) {
	found, diags := analyze(t, map[string]string{"app.py": `
@cactuize(prefix="admin", visibility="private", scopes=["a"], auth=is_admin, network="cactus", warm=1, attributes={"a.b": 1})
class Admin:
    @cactuize(triggers=[http("POST", "/admins/{id}")])
    def set_admin(self, id: str): ...

    @cactuize(visibility="project", warm=0, attributes={"a": {"c": 2}})
    def list(self): ...

@cactuize()
class Bare:
    @cactuize
    def get(self): ...
`})
	if diags != "" {
		t.Fatal(diags)
	}
	set, list := found["Admin.set_admin"], found["Admin.list"]
	if set.Prefix != "admin" || set.Visibility[0] != "private" || set.Scopes[0] != "a" || set.Auth != "is_admin" || set.Network != "cactus" || set.Warm != 1 ||
		set.Entries[0].Params["path"] != "/admins/{id}" {
		t.Errorf("%+v", set)
	}
	if list.Visibility[0] != "project" || list.Warm != 0 || len(list.Attributes["a"].(map[string]any)) != 2 {
		t.Errorf("%+v", list)
	}
	if found["Bare.get"].Prefix != "bare" {
		t.Errorf("%+v", found["Bare.get"])
	}
}

// No decorated method is skipped without a word.
func TestRuns(t *testing.T) {
	found, diags := analyze(t, map[string]string{"a.py": `
@cactuize(on_error=[queue("alerts")], retries=4, auth=check)
class Jobs:
    @cactuize(triggers=[cron("0 3 * * *", timezone="Europe/Paris")])
    def clean(self): ...

    @cactuize(triggers=[queue("mail")], on_error=[], retries=0, on_success=[clean, function("Jobs.clean")])
    def send(self, to: str): ...
`})
	if diags != "" {
		t.Fatal(diags)
	}
	clean, send := found["Jobs.clean"], found["Jobs.send"]
	if p := clean.Entries[0].Params; p["schedule"] != "0 3 * * *" || p["timezone"] != "Europe/Paris" || len(p) != 2 {
		t.Errorf("%v", p)
	}
	if *clean.Retries != 4 || len(clean.OnError) != 1 || clean.OnError[0].Params["name"] != "alerts" || strings.Join(clean.Inherited, " ") != "auth retries on_error" {
		t.Errorf("from the class: %+v", clean)
	}
	if *send.Retries != 0 || len(send.OnError) != 0 || len(send.OnSuccess) != 2 || send.OnSuccess[0].Kind != "function" || send.OnSuccess[0].Params["name"] != "clean" {
		t.Errorf("its own: %+v", send)
	}
}

func TestDecoratedOutOfReach(t *testing.T) {
	const method = "    @cactuize()\n    def get(self): ...\n"
	for name, tc := range map[string]struct{ src, want string }{
		"undecorated class": {"class A:\n" + method, "a.py ln. 3: error [PY008] A.get is decorated, but its class is not"},
		"nested class": {"@cactuize()\nclass A:\n  @cactuize()\n  def ok(self): ...\n  class B:\n    @cactuize()\n    def get(self): ...\n",
			"error [PY008] class B must be at the top level"},
		"class in an if":       {"if True:\n  class A:\n" + method, "error [PY008] class A must be at the top level"},
		"function in an if":    {"if True:\n    @cactuize()\n    def get(): ...\n", "error [PY008] function get must be at the top level"},
		"function in a test":   {"def test():\n    @cactuize()\n    def get(): ...\n", "warning [PY008] function get must be at the top level"},
		"class without any":    {"@cactuize()\nclass A:\n    def get(self): ...\n", "warning [PY009] A has no method"},
		"parent":               {"@cactuize()\nclass P:\n" + method + "@cactuize()\nclass A(P):\n    @cactuize()\n    def other(self): ...\n", "warning [PY008] A inherits get from P"},
		"option of a method":   {"@cactuize(cache=\"5m\")\nclass A:\n" + method, "error [PY004] 'cache' is for the methods of a class"},
		"prefix by position":   {"@cactuize(\"a\")\nclass A:\n" + method, "error [PY005] options must be written by name"},
		"contradicting merges": {"@cactuize(attributes={\"a\": 1, \"a.b\": 2})\nclass A:\n" + method, "error [CFG133] A: attribute"},
	} {
		_, diags := analyze(t, map[string]string{"a.py": tc.src})
		if !strings.Contains(diags, tc.want) || strings.Contains(diags, "\n") {
			t.Errorf("%s: got %q, want %q", name, diags, tc.want)
		}
	}
	_, diags := analyze(t, map[string]string{
		"lib/__init__.py": "", "lib/base.py": "@cactuize()\nclass P:\n" + method,
		"lib/app.py": "from .base import P as Parent\n@cactuize()\nclass A(Parent):\n    @cactuize()\n    def other(self): ...\n",
	})
	if !strings.Contains(diags, "lib/app.py ln. 3: warning [PY008] A inherits get from P") {
		t.Errorf("a parent of another file: %q", diags)
	}
	// Its own version is what is deployed, so there is nothing to say.
	if _, diags := analyze(t, map[string]string{"a.py": "@cactuize()\nclass P:\n" + method + "@cactuize()\nclass A(P):\n" + method}); diags != "" {
		t.Error(diags)
	}
}

func TestFormerNameOfTheClassDecorator(t *testing.T) {
	found, diags := analyze(t, map[string]string{"a.py": "@cactuize_controller(\"o\", visibility=\"private\")\nclass A:\n    @cactuize(entries=[http(\"GET\", \"/\")])\n    def get(self): ...\n"})
	if s := found["A.get"]; diags != "" || s.Prefix != "o" || s.Visibility[0] != "private" {
		t.Errorf("%q %+v", diags, s)
	}
}
