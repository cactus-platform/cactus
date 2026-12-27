package nodeanalyzer

import (
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/lookup/conformance"
)

func needNode(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
}

func analyze(t *testing.T, files map[string]string) lookup.Result {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	res, err := Analyzer{}.Analyze(context.Background(), fsys, ".")
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestConformance(t *testing.T) {
	needNode(t)
	conformance.Run(t, Analyzer{})
}

func TestAllOptions(t *testing.T) {
	needNode(t)
	res := analyze(t, map[string]string{"src/a.js": `
import * as kit from "cactuskit";
import { cactuize as declare, parallel } from "cactuskit";
import * as checks from "./checks.js";

export const a = declare({
  method: "post", path: ` + "`/{id}`" + `, cpu: "500m", maxConcurrency: 3, warm: 2, network: "full",
  id: "0b7a6f0e-5a0c-4a4e-9a51-0d0a3f5f7c11", renamedFrom: "old", auth: checks.key,
  middlewares: [parallel(checks.user, quota), timed],
}, async ({ id, limit = 10, ...rest }) => ({ id }));

export const b = kit.cactuize({ raw: true, auth: () => true }, (request) => new Response(request.body));
`, "src/checks.js": "export const key = 1;", "src/a.test.js": "import 'cactuskit'; not js"})
	if len(res.Diagnostics) != 0 {
		t.Fatal(res.Diagnostics)
	}
	fns := res.Functions()
	if len(fns) != 2 {
		t.Fatalf("%+v", fns)
	}
	a, b := fns[0], fns[1]
	if a.File != "src/a.js" || a.Line != 6 || a.Entries[0].Params["method"] != "POST" || a.Entries[0].Params["path"] != "/{id}" ||
		a.Resources.CPU != "500m" || a.Resources.MaxConcurrency != 3 || a.Warm != 2 || a.Network != "full" || a.RenamedFrom != "old" ||
		a.ID == "" || a.Auth != "key" {
		t.Errorf("a: %+v", a)
	}
	if !reflect.DeepEqual(a.Middlewares, []string{"user", "quota", "timed"}) || !reflect.DeepEqual(a.MiddlewareGroups, [][]string{{"user", "quota"}}) {
		t.Errorf("middlewares: %v %v", a.Middlewares, a.MiddlewareGroups)
	}
	if want := []lookup.Param{{Name: "id", Type: "any", Required: true}, {Name: "limit", Type: "any"}}; !reflect.DeepEqual(a.Args, want) {
		t.Errorf("args: %+v", a.Args)
	}
	if p := b.Entries[0].Params; p["method"] != "ANY" || p["path"] != "/{path...}" || p["request"] != "raw" || b.Auth != "custom" {
		t.Errorf("b: %+v", b)
	}
}

func TestGroupsRunsAndWorkflows(t *testing.T) {
	needNode(t)
	res := analyze(t, map[string]string{"a.ts": `
import { cactuize, chain, cron, http, parallel, queue } from "cactuskit";

export const Admin = cactuize({ prefix: "adm", auth: isAdmin, warm: 1, retries: 4, onError: queue("alerts"), attributes: { "a.b": 1 } }, {
  /** Removes one. */
  remove: cactuize({ method: "DELETE", path: "/{id}", attributes: { a: { c: 2 } } }, ({ id }: { id: string }) => id),
  clean: cactuize({ triggers: [cron("0 3 * * *", "Europe/Paris"), queue("clean")], warm: 0, retries: 0, onSuccess: ["Admin.remove"] }, () => 1),
});
export const Bare = cactuize({}, { get: cactuize({}, () => 1) });
export const buy = cactuize({ workflow: true }, async ({ id }: { id: string }) => id);
/** Orders. */
export const order = chain(["validate", "Admin.remove", parallel("a", "b"), "validate"], { triggers: [http("post", "/"), cron("@daily")], onError: "refund" });
`})
	if len(res.Diagnostics) != 0 {
		t.Fatal(res.Diagnostics)
	}
	found := map[string]lookup.Spec{}
	for _, s := range res.Functions() {
		found[s.Name] = s
	}
	remove, clean := found["Admin.remove"], found["Admin.clean"]
	if remove.Controller != "Admin" || remove.Prefix != "adm" || remove.Auth != "isAdmin" || remove.Warm != 1 || *remove.Retries != 4 || remove.Description != "Removes one." ||
		remove.OnError[0].Params["name"] != "alerts" || len(remove.Attributes["a"].(map[string]any)) != 2 || len(remove.Args) != 1 {
		t.Errorf("remove: %+v", remove)
	}
	if clean.Warm != 0 || *clean.Retries != 0 || clean.OnSuccess[0].Kind != "function" || clean.Entries[0].Params["timezone"] != "Europe/Paris" || clean.Entries[1].Params["name"] != "clean" {
		t.Errorf("clean: %+v", clean)
	}
	if found["Bare.get"].Prefix != "bare" {
		t.Errorf("bare: %+v", found["Bare.get"])
	}
	if b := found["buy"]; b.Workflow == nil || !b.Workflow.Code || b.Entries[0].Params["method"] != "POST" || len(b.Args) != 1 {
		t.Errorf("buy: %+v", b)
	}
	o := found["order"]
	if !o.Graph() || len(o.Workflow.Steps) != 5 || o.Workflow.Steps[1].Name != "Admin_remove" || o.Workflow.Steps[4].Name != "validate_2" ||
		!reflect.DeepEqual(o.Workflow.Steps[4].After, []string{"a", "b"}) || string(o.Workflow.Output) != `"${steps.validate_2}"` || o.Description != "Orders." ||
		o.Entries[0].Params["method"] != "POST" || o.OnError[0].Params["name"] != "refund" {
		t.Errorf("order: %+v %+v", o, o.Workflow)
	}
}

func TestArgumentTypes(t *testing.T) {
	needNode(t)
	res := analyze(t, map[string]string{"a.ts": `
import { cactuize } from "cactuskit";
type Size = "s" | "m";
type Input = { a: number; b?: boolean; c: string[]; d: Size; e: Size | null; f: string | number; g: Date; "h-i": unknown; j: readonly string[] };
export const f = cactuize({}, (input: Input) => input.a);
export const g = cactuize({}, (input) => input);
export const h = cactuize({}, () => 1);
`})
	got := ""
	for _, p := range res.Functions()[0].Args {
		got += p.Name + ":" + p.Type
		if !p.Required {
			got += "?"
		}
		got += " "
	}
	if got != "a:number b:bool? c:array d:string e:string f:any g:object h-i:any j:array " {
		t.Error(got)
	}
	if len(res.Functions()) != 3 || len(res.Functions()[1].Args) != 0 {
		t.Errorf("%+v", res.Functions())
	}
}

func TestDiagnostics(t *testing.T) {
	needNode(t)
	const head = "import { cactuize, http, parallel } from \"cactuskit\";\n"
	fn := func(options string) string { return head + "export const f = cactuize(" + options + ", () => 1);\n" }
	for _, tc := range []struct {
		want  string // code, and a part of the message
		files map[string]string
	}{
		{"", map[string]string{"a.ts": fn("{}")}},
		{"JS001 syntax", map[string]string{"a.js": head + "export const = 1"}},
		{"", map[string]string{"other.js": "not javascript"}},
		{"JS002", map[string]string{"a.js": fn("{ middlewares: chain }")}},
		{"JS002", map[string]string{"a.js": fn("{ middlewares: [(r, next) => next(r)] }")}},
		{"JS002", map[string]string{"a.js": fn("{ middlewares: [parallel(parallel(a))] }")}},
		{"JS003", map[string]string{"a.js": head + "const f = cactuize({}, () => 1);"}},
		{"JS003", map[string]string{"a.js": head + "export default cactuize({}, () => 1);"}},
		{"JS003", map[string]string{"a.js": head + "module.exports.f = cactuize({}, () => 1);"}},
		{"JS004 'colour'", map[string]string{"a.js": fn(`{ colour: "red" }`)}},
		{"JS005", map[string]string{"a.js": fn("{ ...shared }")}},
		{"JS005", map[string]string{"a.js": fn("shared")}},
		{"JS005 'memory'", map[string]string{"a.js": fn("{ memory }")}},
		{"JS005 'warm'", map[string]string{"a.js": fn("{ warm: 1 + 1 }")}},
		{"JS005 'method'", map[string]string{"a.js": fn(`{ method: "FETCH" }`)}},
		{"JS005 'network'", map[string]string{"a.js": fn(`{ network: "scoped" }`)}},
		{"JS005 'entries'", map[string]string{"a.js": fn(`{ entries: [http("GET", path)] }`)}},
		{"JS005 'visibility'", map[string]string{"a.js": fn("{ visibility: who }")}},
		{"JS005 'scopes'", map[string]string{"a.js": fn(`{ scopes: ["a", b] }`)}},
		{"JS005 'attributes'", map[string]string{"a.js": fn(`{ attributes: { "a.v1": { x: value } } }`)}},
		{"JS005 'attributes'", map[string]string{"a.js": fn(`{ attributes: { ...shared } }`)}},
		{"JS005 'attributes'", map[string]string{"a.js": fn(`{ attributes: { "a.v1": [1] } }`)}},
		{"JS005 either", map[string]string{"a.js": fn(`{ path: "/x", entries: [http("GET")] }`)}},
		{"JS003 in place", map[string]string{"a.js": head + "export const G = cactuize({}, { helper });"}},
		{"JS003 at least one", map[string]string{"a.js": head + "export const G = cactuize({}, {});"}},
		{"JS004 'method'", map[string]string{"a.js": head + `export const G = cactuize({ method: "GET" }, { f: cactuize({}, () => 1) });`}},
		{"JS004 'prefix'", map[string]string{"a.js": fn(`{ prefix: "a" }`)}},
		{"JS004 'description'", map[string]string{"a.js": fn(`{ description: "a" }`)}},
		{"JS005 'triggers'", map[string]string{"a.js": fn("{ triggers: [cron(time)] }") + "import { cron } from 'cactuskit';"}},
		{"JS005 'onError'", map[string]string{"a.js": fn("{ onError: [other] }")}},
		{"JS005 'retries'", map[string]string{"a.js": fn("{ retries: -1 }")}},
		{"JS006", map[string]string{"a.js": head + "export const G = cactuize({}, { _f: cactuize({}, () => 1) });"}},
		{"JS003 chain", map[string]string{"a.js": "import { chain } from \"cactuskit\"; const c = chain([\"a\"]);"}},
		{"JS014", map[string]string{"a.js": "import { chain } from \"cactuskit\"; export const c = chain([f]);"}},
		{"JS014", map[string]string{"a.js": "import { chain } from \"cactuskit\"; export const c = chain([]);"}},
		{"JS004 'method'", map[string]string{"a.js": "import { chain } from \"cactuskit\"; export const c = chain([\"a\"], { method: 1 });"}},
		{"JS006", map[string]string{"a.js": head + "export const _f = cactuize({}, () => 1);"}},
		{"JS007 a.js", map[string]string{"a.js": fn("{}"), "b.js": head + "export const F = cactuize({}, () => 1);"}},
		{"JS008", map[string]string{"a.js": head + "export const f = cactuize({});"}},
		{"JS009", map[string]string{"a.ts": head + "export const f = cactuize({}, (r: Request) => 1);"}},
		{"JS010 enum", map[string]string{"a.ts": fn("{}") + "enum E { A }"}},
		{"JS010 parameter property", map[string]string{"a.ts": fn("{}") + "import './b.ts';", "b.ts": "class C { constructor(private x: number) {} }"}},
		{"", map[string]string{"a.ts": fn("{}") + "declare enum E { A }\nnamespace N { export type T = 1 }", "unused.ts": "enum E { A }"}},
		{`JS011 write "./b.ts"`, map[string]string{"a.ts": fn("{}") + "import './b';", "b.ts": ""}},
		{`JS011 write "../lib/b.ts"`, map[string]string{"src/a.ts": fn("{}") + "export * from '../lib/b.js';", "lib/b.ts": ""}},
		{"JS011 outside", map[string]string{"a.ts": fn("{}") + "import '../x.ts';"}},
		{"", map[string]string{"a.ts": fn("{}") + "import type { X } from './missing';\nimport data from './d.json' with { type: 'json' };", "d.json": "{}"}},
		{"JS012 npm install", map[string]string{"a.js": fn("{}"), "package.json": `{"dependencies":{"x":"1"}}`}},
		{"JS012 yarn.lock", map[string]string{"a.js": fn("{}"), "package.json": `{"dependencies":{"x":"1"}}`, "yarn.lock": ""}},
		{"JS013 module", map[string]string{"a.js": fn("{}"), "package.json": `{"type":"commonjs"}`}},
		{"", map[string]string{"a.mjs": fn("{}"), "package.json": `{"type":"commonjs"}`}},
		{"JS012 valid", map[string]string{"a.js": fn("{}"), "package.json": `{`}},
		{"", map[string]string{"a.js": fn("{}"), "package.json": `{"devDependencies":{"x":"1"}}`}},
	} {
		var got []string
		for _, d := range analyze(t, tc.files).Diagnostics {
			got = append(got, d.Code+" "+d.Message)
			if d.File == "" || (d.Line == 0 && d.File != "package.json") {
				t.Errorf("%v: no position: %+v", tc.files, d)
			}
		}
		code, part, _ := strings.Cut(tc.want, " ")
		if tc.want == "" && len(got) == 0 {
			continue
		}
		if tc.want == "" || len(got) != 1 || !strings.HasPrefix(got[0], code) || !strings.Contains(got[0], part) {
			t.Errorf("want %q, got %q for %v", tc.want, got, tc.files)
		}
	}
}
