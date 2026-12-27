package pyanalyzer

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
)

func TestModules(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	files := map[string]string{
		"pkg/__init__.py": "", "pkg/a.py": "", "pkg/b.py": "from . import a", "pkg/sub/__init__.py": "", "pkg/sub/c.py": "from ..b import x",
		"flat.py": "", "requests_like.py": "", "bare/m.py": "",
	}
	for code, want := range map[string]string{
		"import json, requests":   "app.py",
		"import flat":             "app.py flat.py",
		"import pkg.a":            "app.py pkg/__init__.py pkg/a.py",
		"from pkg import a":       "app.py pkg/__init__.py pkg/a.py",
		"from pkg import missing": "app.py pkg/__init__.py",
		"from pkg.b import f":     "app.py pkg/__init__.py pkg/a.py pkg/b.py",
		"from pkg.sub.c import f": "app.py pkg/__init__.py pkg/a.py pkg/b.py pkg/sub/__init__.py pkg/sub/c.py",
		"from pkg import *":       "app.py pkg/__init__.py pkg/a.py pkg/b.py pkg/sub/__init__.py pkg/sub/c.py",
		"import bare.m":           "app.py bare/m.py",
		"def f():\n  try:\n    import flat\n  except ImportError: pass": "app.py flat.py",
		"serve('flat:main')":                  "app.py flat.py",
		"APPS = ['pkg.a']":                    "app.py pkg/__init__.py pkg/a.py",
		"import importlib":                    "? line 1 uses importlib",
		"from importlib import import_module": "? line 1 uses importlib",
		"x = __import__(name)":                "? line 1 uses __import__",
		"exec(open(p).read())":                "? line 1 uses exec",
		"import sys\nsys.path.append('lib')":  "? line 2 uses sys.path",
		"run(['python', 'flat.py'])":          "? line 1 names a Python file",
		"\"\"\"See flat.py\"\"\"":             "app.py",
	} {
		fsys := fstest.MapFS{"app.py": {Data: []byte(code)}}
		for name, text := range files {
			fsys[name] = &fstest.MapFile{Data: []byte(text)}
		}
		res, err := Analyzer{}.Analyze(context.Background(), fsys, ".")
		if err != nil {
			t.Fatal(err)
		}
		got, unknown := res.Files("app.py")
		have := strings.Join(got, " ")
		if unknown != "" {
			have = "? " + strings.TrimPrefix(unknown, "app.py: ")
		}
		if have != want {
			t.Errorf("%q: %s, want %s", code, have, want)
		}
	}
	res, err := Analyzer{}.Analyze(context.Background(), fstest.MapFS{"app.py": {}, "sitecustomize.py": {Data: []byte("import x")}, "x.py": {}, "y.py": {}}, ".")
	if got, _ := res.Files("app.py"); err != nil || strings.Join(got, " ") != "app.py sitecustomize.py x.py" {
		t.Errorf("Python loads sitecustomize by itself: %v %v", got, err)
	}
	// The packages that a module is in run before it.
	res, _ = Analyzer{}.Analyze(context.Background(), fstest.MapFS{"p/__init__.py": {}, "p/app.py": {}, "p/other.py": {}}, ".")
	if got, _ := res.Files("p/app.py"); strings.Join(got, " ") != "p/__init__.py p/app.py" {
		t.Errorf("%v", got)
	}
}
