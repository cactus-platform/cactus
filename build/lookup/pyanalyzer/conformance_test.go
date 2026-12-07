package pyanalyzer

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
)

func TestConformance(t *testing.T) {
	type shared struct {
		Name      string           `json:"name"`
		Args      []lookup.Param   `json:"args"`
		Entries   []lookup.Binding `json:"entries"`
		Resources lookup.Resources `json:"resources"`
	}
	raw, err := os.ReadFile("../testdata/conformance/expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []shared
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	res, err := Analyzer{}.Analyze(context.Background(), os.DirFS("../testdata/conformance/python"), ".")
	if err != nil {
		t.Fatal(err)
	}
	var got []shared
	for _, s := range res.Functions() {
		got = append(got, shared{Name: s.Name, Args: s.Args, Entries: s.Entries, Resources: s.Resources})
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}
