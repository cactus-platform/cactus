package pyanalyzer

import (
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

const orders = `
from cactuskit import cactuize, cactuize_controller, http, graphql, kafka, response, function, Resources, Optimize, scoped

@cactuize_controller(prefix="orders", middlewares=[auth], isolation="pod", resources=Resources(memory="256Mi"))
class Orders:
    @cactuize(entries=[http("post", "/"), graphql(mutation="createOrder")],
              exits=[response(), kafka("orders.created")],
              pre=[validate], then=["notify"], warm=2,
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
	if len(c.Exits) != 2 || c.Exits[1].Params["topic"] != "orders.created" {
		t.Fatalf("exits: %+v", c.Exits)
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
	if len(c.Middlewares) != 1 || c.Middlewares[0] != "auth" || c.Pre[0] != "validate" || c.Then[0] != "notify" {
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
		`warm=1+1`:                                  "PY005",
		`warm="2"`:                                  "PY005",
		`warm=True`:                                 "PY005",
		`resources=Resources(memory=MEM)`:           "PY005",
		`resources=LIMITS`:                          "PY005",
		`entries=[http("GET", PATH)]`:               "PY005",
		`entries=ENTRIES`:                           "PY005",
		`renamed_from=OLD`:                          "PY005",
		`**options`:                                 "PY005",
		`method=ApiMethod.FETCH`:                    "PY005",
		`colour="red"`:                              "PY004",
		`middleware=check`:                          "PY004",
		`secrets=make_secrets(), env=ENV`:           "", // reserved: nothing reads them
		`labels={"a": "b"}`:                         "PY004",
		`visibility=WHO`:                            "PY005",
		`visibility=["project", WHO]`:               "PY005",
		`scopes=[1]`:                                "PY005",
		`attributes=make()`:                         "PY005",
		`attributes={"a.v1": {"x": VALUE}}`:         "PY005",
		`attributes={"a.v1": {"x": None}}`:          "PY005",
		`attributes={"a.v1": [1]}`:                  "PY005",
		`attributes={**SHARED}`:                     "PY005",
		`network=scoped(functions=["a"])`:           "",
		`resources=Resources("500m", memory="1Gi")`: "",
		`ApiProtocol.HTTP, ApiMethod.POST`:          "",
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
