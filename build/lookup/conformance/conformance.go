// Package conformance checks that every language analyzer describes the same
// functions the same way.
package conformance

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
)

// function is what the languages have in common. Names are compared in lower
// case: Go only exports capitalised ones.
type function struct {
	Name      string           `json:"name"`
	Args      []lookup.Param   `json:"args"`
	Entries   []lookup.Binding `json:"entries"`
	Resources lookup.Resources `json:"resources"`

	Network      string         `json:"network"`
	Warm         int            `json:"warm"`
	WarmDeclared bool           `json:"warm_declared"`
	Stateful     bool           `json:"stateful"`
	Cache        string         `json:"cache"`
	Vary         []string       `json:"vary"`
	Description  string         `json:"description"`
	Visibility   []string       `json:"visibility"`
	Scopes       []string       `json:"scopes"`
	Attributes   map[string]any `json:"attributes"`

	Controller string           `json:"controller"`
	Prefix     string           `json:"prefix"`
	Retries    *int             `json:"retries"`
	OnSuccess  []lookup.Binding `json:"on_success"`
	OnError    []lookup.Binding `json:"on_error"`
	Inherited  []string         `json:"inherited"`
	Workflow   *lookup.Workflow `json:"workflow"`
}

// Run analyzes the program at testdata/conformance/<language>. It is called from
// the test of an analyzer package, next to testdata.
func Run(t *testing.T, a lookup.Analyzer) {
	t.Helper()
	const dir = "../testdata/conformance/"
	raw, err := os.ReadFile(dir + "expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []function
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	res, err := a.Analyze(context.Background(), os.DirFS(dir+a.Language()), ".")
	if err != nil || len(res.Diagnostics) != 0 {
		t.Fatalf("%v %v", err, res.Diagnostics)
	}
	var got []function
	for _, s := range res.Functions() {
		attributes, err := lookup.NormalizeAttributes(s.Attributes)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, function{
			Name: strings.ToLower(s.Name), Args: append([]lookup.Param{}, s.Args...), Entries: s.Entries, Resources: s.Resources,
			Network: s.Network, Warm: s.Warm, WarmDeclared: s.WarmDeclared, Stateful: s.Stateful, Cache: s.Cache, Vary: s.Vary, Description: s.Description,
			Visibility: s.Visibility, Scopes: s.Scopes, Attributes: attributes,
			Controller: strings.ToLower(s.Controller), Prefix: s.Prefix, Retries: s.Retries, OnSuccess: lower(s.OnSuccess), OnError: lower(s.OnError),
			Inherited: s.Inherited, Workflow: s.Workflow,
		})
	}
	// Languages find functions in the order of their files and declarations.
	byName := func(a, b function) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(got, byName)
	slices.SortFunc(want, byName)
	if !reflect.DeepEqual(got, want) {
		a, _ := json.MarshalIndent(got, "", " ")
		b, _ := json.MarshalIndent(want, "", " ")
		t.Fatalf("got  %s\nwant %s", a, b)
	}
}

// lower gives the names of functions the case of those in expected.json.
func lower(to []lookup.Binding) []lookup.Binding {
	for _, b := range to {
		if b.Kind == "function" {
			b.Params["name"] = strings.ToLower(b.Params["name"])
		}
	}
	return to
}
