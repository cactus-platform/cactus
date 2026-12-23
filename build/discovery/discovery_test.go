package discovery

import (
	"errors"
	"testing"
	"testing/fstest"
)

func rt() Runtime { return Runtime{Detectors: []Detector{Go{}, Python{}, Node{}}} }

func TestDiscoverPython(t *testing.T) {
	fsys := fstest.MapFS{"requirements.txt": {Data: []byte("requests")}, "app.py": {}}
	got, err := rt().Discover(fsys, "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := RuntimeSpec{Language: "python", Version: "3.12", ID: "python3.12", Manifest: "requirements.txt", Root: "."}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestDiscoverPythonWithoutManifestAndHint(t *testing.T) {
	fsys := fstest.MapFS{"src/app.py": {}}
	got, err := rt().Discover(fsys, "src", "python3.11")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "python3.11" || got.Version != "3.11" || got.Manifest != "" || got.Root != "src" {
		t.Fatalf("unexpected %+v", got)
	}
}

func TestDiscoverGo(t *testing.T) {
	fsys := fstest.MapFS{"go.mod": {Data: []byte("module x\n\ngo 1.23\n")}}
	got, err := rt().Discover(fsys, "", "")
	if err != nil || got.Language != "go" || got.ID != "go1.23" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDiscoverUnknown(t *testing.T) {
	if _, err := rt().Discover(fstest.MapFS{"README.md": {}}, "", ""); !errors.Is(err, ErrUnknownRuntime) {
		t.Fatalf("err = %v", err)
	}
}

func TestHintChoosesTheLanguage(t *testing.T) {
	fsys := fstest.MapFS{"go.mod": {Data: []byte("module x\n\ngo 1.23\n")}, "app.py": {}}
	got, err := rt().Discover(fsys, "", "python3.12")
	if err != nil || got.Language != "python" {
		t.Fatalf("got %+v, %v", got, err)
	}
	// a bare language keeps the detected version
	if got, err = rt().Discover(fsys, "", "go"); err != nil || got.ID != "go1.23" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestHintWithoutMatchingSourceOrSupport(t *testing.T) {
	for _, hint := range []string{"go1.23", "ruby3.3"} {
		if _, err := rt().Discover(fstest.MapFS{"app.py": {}}, "", hint); !errors.Is(err, ErrUnknownRuntime) {
			t.Fatalf("hint %q: err = %v", hint, err)
		}
	}
}

func TestDiscoverNode(t *testing.T) {
	manifest := func(engines string) fstest.MapFS {
		return fstest.MapFS{"package.json": {Data: []byte(`{"engines":{"node":"` + engines + `"}}`)}}
	}
	for _, tc := range []struct {
		name string
		fsys fstest.MapFS
		hint string
		want string
	}{
		{"files only", fstest.MapFS{"app.ts": {}}, "", "node24"},
		{"no engines", fstest.MapFS{"package.json": {Data: []byte("{}")}}, "", "node24"},
		{"hint", manifest("24"), "node22", "node22"},
		{"any", manifest("*"), "", "node24"},
		{"at least", manifest(">=18"), "", "node24"},
		{"at least, spaced", manifest(">= 25.1"), "", "node26"},
		{"caret", manifest("^22.18.0"), "", "node22"},
		{"wildcard", manifest("22.x"), "", "node22"},
		{"range", manifest(">=20 <24"), "", "node22"},
		{"range into a major", manifest(">=20 <24.5"), "", "node24"},
		{"after a major", manifest(">24"), "", "node26"},
		{"hyphen", manifest("18 - 22"), "", "node22"},
		{"alternatives", manifest("^18 || ^26"), "", "node26"},
		{"python with tools", fstest.MapFS{"package.json": {Data: []byte("{}")}, "app.py": {}}, "", "python3.12"},
	} {
		got, err := rt().Discover(tc.fsys, "", tc.hint)
		if err != nil || got.ID != tc.want {
			t.Errorf("%s: got %+v, %v, want %s", tc.name, got, err, tc.want)
		}
	}
	for _, engines := range []string{"^18", "<22", "lts/*"} {
		if _, err := rt().Discover(manifest(engines), "", ""); !errors.Is(err, ErrUnknownRuntime) {
			t.Errorf("engines %q: err = %v", engines, err)
		}
	}
}
