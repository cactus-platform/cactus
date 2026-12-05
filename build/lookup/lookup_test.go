package lookup

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
)

type fakeAnalyzer struct{}

func (fakeAnalyzer) Language() string { return "python" }
func (fakeAnalyzer) Analyze(context.Context, fs.FS, string) (Result, error) {
	return Result{
		Controllers: []Controller{{Name: "Orders", Children: []Spec{{Name: "Orders.create"}, {Name: "Orders.list"}}}, {Name: "", Children: []Spec{{Name: "ping"}}}},
		Diagnostics: []Diagnostic{{Severity: SeverityError, Code: "C001", Message: "bad", Line: 5}},
	}, nil
}

func TestFind(t *testing.T) {
	f := New(fakeAnalyzer{})
	res, err := f.Find(context.Background(), "python", fstest.MapFS{}, ".")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(res.Functions()); got != 3 {
		t.Fatalf("Functions() = %d, want 3", got)
	}
	if !HasErrors(res.Diagnostics) {
		t.Fatal("HasErrors should be true")
	}
	if _, err := f.Find(context.Background(), "cobol", fstest.MapFS{}, "."); err == nil {
		t.Fatal("unknown language must fail")
	}
}

func TestDiagnosticString(t *testing.T) {
	d := Diagnostic{Severity: SeverityError, Code: "C001", Message: "unknown middleware", Line: 5}
	if got, want := d.String(), "ln. 5: error [C001] unknown middleware"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := (Diagnostic{Severity: SeverityWarning, Code: "W1", Message: "m"}).String(); got != "warning [W1] m" {
		t.Fatalf("got %q", got)
	}
}
