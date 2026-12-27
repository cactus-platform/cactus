package goanalyzer

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/lookup"
)

func analyze(t *testing.T, files map[string]string) (names []string, codes []string) {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	res, err := Analyzer{}.Analyze(context.Background(), fsys, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.Functions() {
		names = append(names, f.Name)
	}
	for _, d := range res.Diagnostics {
		codes = append(codes, d.Code)
	}
	return names, codes
}

func TestFindsDeclaredFunctions(t *testing.T) {
	res, err := Analyzer{}.Analyze(context.Background(), fstest.MapFS{
		"src/shop/orders.go": {Data: []byte(`package shop

import ctx "context"

// Create makes an order.
//
//cactus:function method=post path=/{id} memory=128Mi warm=2
func Create(c ctx.Context, in map[string]any) (any, error) { return nil, nil }

// Helper is not declared.
func Helper() {}
`)},
		"src/shop/orders_test.go": {Data: []byte("not go")},
		"src/vendor/x/x.go":       {Data: []byte("not go")},
		"src/nested/go.mod":       {Data: []byte("module other")},
		"src/nested/n.go":         {Data: []byte("not go")},
	}, "src")
	if err != nil || len(res.Diagnostics) != 0 {
		t.Fatalf("%v %v", err, res.Diagnostics)
	}
	fns := res.Functions()
	if len(fns) != 1 {
		t.Fatalf("got %+v", fns)
	}
	f := fns[0]
	if f.Name != "Create" || f.File != "shop/orders.go" || f.Warm != 2 || f.Resources.Memory != "128Mi" ||
		f.Entries[0].Params["method"] != "POST" || f.Entries[0].Params["path"] != "/{id}" {
		t.Fatalf("got %+v", f)
	}
}

func TestControllersAndTriggers(t *testing.T) {
	res, err := Analyzer{}.Analyze(context.Background(), fstest.MapFS{
		"a/admin.go": {Data: []byte(`package a

import "context"

//cactus:function
func (a *Admin) List(context.Context) ([]string, error) { return nil, nil }

type (
	// Not a controller.
	Other struct{}

	//cactus:controller visibility=private scopes=a
	Admin struct{}
)

//cactus:controller
type Empty struct{}

//cactus:function
//cactus:http GET
//cactus:http post /{id}
func Both(context.Context) (int, error) { return 0, nil }
`)},
		"b/admin.go": {Data: []byte("package b\n\n// Admin has the same name in another package, and is no controller.\ntype Admin struct{}\n")},
	}, ".")
	if err != nil || len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != "GO013" || res.Diagnostics[0].Severity != lookup.SeverityWarning {
		t.Fatalf("%v %v", err, res.Diagnostics)
	}
	found := map[string]lookup.Spec{}
	for _, f := range res.Functions() {
		found[f.Name] = f
	}
	if l := found["Admin.List"]; l.Prefix != "admin" || l.Visibility[0] != "private" || l.File != "a/admin.go" || len(found) != 2 {
		t.Errorf("%+v", found)
	}
	if e := found["Both"].Entries; len(e) != 2 || e[0].Params["path"] != "/" || e[1].Params["method"] != "POST" || e[1].Params["path"] != "/{id}" {
		t.Errorf("%+v", e)
	}
}

func TestDiagnostics(t *testing.T) {
	const head = "package a\n\nimport \"context\"\n\n//cactus:function"
	const ok = "\nfunc F(context.Context) (int, error) { return 0, nil }\n"
	tests := []struct {
		code  string
		files map[string]string
	}{
		{"GO001", map[string]string{"a/a.go": "package a\nfunc {"}},
		{"GO002", map[string]string{"main.go": "package main\n\nimport \"context\"\n\n//cactus:function" + ok}},
		{"GO003", map[string]string{"a/internal/b/b.go": head + ok}},
		{"GO004", map[string]string{"a/a.go": head + "\nfunc (T) F(context.Context) (int, error) { return 0, nil }\n"}},
		{"GO005", map[string]string{"a/a.go": head + "\nfunc f(context.Context) (int, error) { return 0, nil }\n"}},
		{"GO006", map[string]string{"a/a.go": head + "\nfunc F[T any](context.Context) (int, error) { return 0, nil }\n"}},
		{"GO007", map[string]string{"a/a.go": head + "\nfunc F(string) (int, error) { return 0, nil }\n"}},
		{"GO007", map[string]string{"a/a.go": head + "\nfunc F(context.Context, ...int) (int, error) { return 0, nil }\n"}},
		{"GO008", map[string]string{"a/a.go": head + ok, "b/b.go": head + ok}},
		{"GO009", map[string]string{"a/a.go": head + " colour=red" + ok}},
		{"GO009", map[string]string{"a/a.go": head + " method=FETCH" + ok}},
		{"GO010", map[string]string{"a/a.go": head + "\n//cactus:attribute tool" + ok}},
		{"GO010", map[string]string{"a/a.go": head + "\n//cactus:attribute a.x=1\n//cactus:attribute a.x=2" + ok}},
		{"GO009", map[string]string{"a/a.go": head + " prefix=a" + ok}},
		{"GO009", map[string]string{"a/a.go": head + " retries=-1" + ok}},
		{"GO009", map[string]string{"a/a.go": head + " on_error=topic:a" + ok}},
		{"GO009", map[string]string{"a/a.go": head + "\n//cactus:cron 0 3 * *" + ok}},
		{"GO009", map[string]string{"a/a.go": head + "\n//cactus:crom @daily" + ok}},
		{"GO009", map[string]string{"a/a.go": head + " path=/a\n//cactus:http GET /b" + ok}},
		{"GO009", map[string]string{"a/a.go": head + ok + "\n//cactus:controller method=GET\ntype T struct{}\n\n//cactus:function\nfunc (T) G(context.Context) (int, error) { return 0, nil }\n"}},
		{"GO005", map[string]string{"a/a.go": head + ok + "\n//cactus:controller\ntype t struct{}\n"}},
		{"GO012", map[string]string{"a/a.go": "package a\n\n//cactus:cron @daily\nfunc F() {}\n"}},
		{"GO012", map[string]string{"a/a.go": "package a\n\n//cactus:function\n\nfunc F() {}\n"}},
		{"GO012", map[string]string{"a/a.go": "package a\n\n//cactus:controller\nvar x = 1\n"}},
	}
	for _, tc := range tests {
		_, codes := analyze(t, tc.files)
		if len(codes) != 1 || codes[0] != tc.code {
			t.Errorf("want %s, got %v for %v", tc.code, codes, tc.files)
		}
	}
}
