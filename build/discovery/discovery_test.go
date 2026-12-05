package discovery

import (
	"errors"
	"testing"
	"testing/fstest"
)

func rt() Runtime { return Runtime{Detectors: []Detector{Go{}, Python{}}} }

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

func TestHintOfOtherLanguageIgnored(t *testing.T) {
	fsys := fstest.MapFS{"app.py": {}}
	got, _ := rt().Discover(fsys, "", "go1.23")
	if got.ID != "python3.12" {
		t.Fatalf("hint for another language must be ignored: %+v", got)
	}
}
