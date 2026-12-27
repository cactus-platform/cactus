package nodeanalyzer

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
)

func TestModules(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	files := map[string]string{
		"package.json": `{"name": "shop", "type": "module", "imports": {"#x": "./lib/a.ts"}}`,
		"lib/a.ts":     "export const a = 1;", "lib/b.ts": `export * from "./a.ts";`, "lib/types.ts": "export type T = 1;", "worker.js": `import "./lib/a.ts";`,
		"plain.js": "", "old.cjs": "", "a.test.ts": "", "data.json": "{}",
	}
	for code, want := range map[string]string{
		`import fs from "node:fs";`:                                  "app.ts",
		`import { a } from "./lib/a.ts";`:                            "app.ts lib/a.ts",
		`import { a } from "./lib/b.ts";`:                            "app.ts lib/a.ts lib/b.ts",
		`import type { T } from "./lib/types.ts";`:                   "app.ts",
		`const m = await import("./lib/a.ts");`:                      "app.ts lib/a.ts",
		`const m = await import(name);`:                              "? line 3 imports a module that is not written out",
		"const m = await import(`./lib/${name}.ts`);":                "? line 3 imports a module that is not written out",
		`new Worker(new URL("./worker.js", import.meta.url));`:       "app.ts lib/a.ts worker.js",
		`new Worker(file);`:                                          "? line 3 uses Worker with something that is not written out",
		`import data from "./data.json" with { type: "json" };`:      "app.ts",
		`const x = require("./plain");`:                              "app.ts plain.js",
		`import "#x";`:                                               "? line 3 imports #x, which package.json maps",
		`import "shop/lib/a.ts";`:                                    "? line 3 imports shop/lib/a.ts, which package.json maps",
		`eval(code);`:                                                "? line 3 uses eval with something that is not written out",
		`import "./a.test.ts";`:                                      "? it is not a module that Cactus reads",
		`import "./lib/a.ts"; const w = "https://example.com/x.js";`: "app.ts lib/a.ts",
	} {
		fsys := fstest.MapFS{"app.ts": {Data: []byte("import { cactuize } from \"cactuskit\";\nexport const f = cactuize({}, () => 1);\n" + code)}}
		for name, text := range files {
			fsys[name] = &fstest.MapFile{Data: []byte(text)}
		}
		res, err := Analyzer{}.Analyze(context.Background(), fsys, ".")
		if err != nil || len(res.Diagnostics) > 0 {
			t.Fatalf("%s: %v %v", code, err, res.Diagnostics)
		}
		got, unknown := res.Files("app.ts")
		have := strings.Join(got, " ")
		if unknown != "" {
			_, why, _ := strings.Cut(unknown, ": ")
			have = "? " + why
		}
		if have != want {
			t.Errorf("%s: %s, want %s", code, have, want)
		}
	}
}
