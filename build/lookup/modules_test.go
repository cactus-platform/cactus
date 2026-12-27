package lookup

import (
	"slices"
	"testing"
)

func TestFiles(t *testing.T) {
	r := Result{Always: []string{"site"}, Modules: map[string]Module{
		"a": {Needs: []string{"b", "data.json"}}, "b": {Needs: []string{"c", "a"}}, "c": {}, "d": {Needs: []string{"e"}}, "e": {Unknown: "it uses exec"}, "site": {},
	}}
	if files, unknown := r.Files("a"); unknown != "" || !slices.Equal(files, []string{"a", "b", "c", "site"}) {
		t.Errorf("%v %q", files, unknown)
	}
	if files, unknown := r.Files("d"); files != nil || unknown != "e: it uses exec" {
		t.Errorf("%v %q", files, unknown)
	}
	if _, unknown := r.Files("gone"); unknown == "" {
		t.Error("a file nobody looked at is not known")
	}
}
