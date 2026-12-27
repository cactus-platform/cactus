package pyanalyzer

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/trigger"
)

// The analyzer knows the same kinds as the table, with the same parameters.
func TestTriggersOfTheTable(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	for _, k := range trigger.Kinds {
		var args, names []string
		for _, p := range k.Params {
			if !p.Internal {
				args, names = append(args, fmt.Sprintf("%q", "GET")), append(names, p.Name)
			}
		}
		src := fmt.Sprintf("@cactuize(entries=[%s(%s)])\ndef fn(event): ...\n", k.Name, strings.Join(args, ", "))
		res, err := Analyzer{}.Analyze(context.Background(), fstest.MapFS{"a.py": {Data: []byte(src)}}, ".")
		if err != nil || len(res.Diagnostics) > 0 {
			t.Fatalf("%s: %v %v", k.Name, err, res.Diagnostics)
		}
		got := res.Functions()[0].Entries
		if len(got) != 1 || got[0].Kind != k.Name || len(got[0].Params) != len(names) {
			t.Fatalf("%s: %+v, want the parameters %v", k.Name, got, names)
		}
		for _, name := range names {
			if got[0].Params[name] == "" {
				t.Errorf("%s: %s is not read", k.Name, name)
			}
		}
	}
}
