package factory

import (
	"archive/tar"
	"errors"
	"io"
	"testing"

	"github.com/cactus-platform/cactus/build/discovery"
)

type fake struct{}

func (fake) Language() string { return "fake" }
func (fake) Render(Input) (BuildContext, error) {
	return Finalize([]File{{Path: "b", Mode: 0o644, Data: []byte("2")}, {Path: "Dockerfile", Mode: 0o644, Data: []byte("FROM x")}}), nil
}

func TestRenderDispatchAndHash(t *testing.T) {
	r := New(fake{})
	a, err := r.Render(Input{Runtime: discovery.RuntimeSpec{Language: "fake"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := r.Render(Input{Runtime: discovery.RuntimeSpec{Language: "fake"}})
	if a.Hash != b.Hash || len(a.Hash) != 64 {
		t.Fatalf("hash must be stable: %s %s", a.Hash, b.Hash)
	}
	if a.Files[0].Path != "Dockerfile" || a.Dockerfile != "FROM x" {
		t.Fatalf("files must be sorted: %+v", a.Files)
	}
	if _, err := r.Render(Input{Runtime: discovery.RuntimeSpec{Language: "cobol"}}); err == nil {
		t.Fatal("unknown language must fail")
	}
}

func TestHashChangesWithContent(t *testing.T) {
	x := Finalize([]File{{Path: "Dockerfile", Mode: 0o644, Data: []byte("a")}})
	y := Finalize([]File{{Path: "Dockerfile", Mode: 0o644, Data: []byte("b")}})
	z := Finalize([]File{{Path: "Dockerfile", Mode: 0o755, Data: []byte("a")}})
	if x.Hash == y.Hash || x.Hash == z.Hash {
		t.Fatal("hash must cover content and mode")
	}
}

func TestTar(t *testing.T) {
	r, err := Finalize([]File{{Path: "Dockerfile", Mode: 0o644, Data: []byte("FROM x")}, {Path: "app/a.py", Mode: 0o644, Data: []byte("1")}}).Tar()
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(r)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	if len(names) != 2 || names[0] != "Dockerfile" || names[1] != "app/a.py" {
		t.Fatalf("tar entries: %v", names)
	}
}
