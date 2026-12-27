package pyanalyzer

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/lookup"
)

func TestChain(t *testing.T) {
	src := `
import itertools
from itertools import chain as other
from cactuskit import cactuize, chain, parallel, http, queue
from mail import send as send_email

@cactuize()
def validate(id): ...

order = chain(validate, "Shop.charge", parallel(send_email, "update"), validate, triggers=[http("POST", "/")], visibility="project", on_error=[queue("alerts")])
fine = list(other([1], [2])) + list(itertools.chain([1]))
`
	res, err := Analyzer{}.Analyze(t.Context(), fstest.MapFS{"app.py": {Data: []byte(src)}, "mail.py": {Data: []byte("")}}, ".")
	if err != nil || len(res.Diagnostics) != 0 {
		t.Fatal(err, res.Diagnostics)
	}
	s := res.Functions()[1]
	if s.Name != "order" || !s.Graph() || s.Line != 10 || s.Visibility[0] != "project" || s.Entries[0].Kind != "http" || s.OnError[0].Params["name"] != "alerts" {
		t.Errorf("%+v", s)
	}
	got, _ := json.Marshal(s.Workflow)
	want := `{"steps":[{"name":"validate","line":10,"call":"validate"},` +
		`{"name":"Shop_charge","line":10,"after":["validate"],"call":"Shop.charge","input":"${steps.validate}"},` +
		`{"name":"send","line":10,"after":["Shop_charge"],"call":"send","input":"${steps.Shop_charge}"},` +
		`{"name":"update","line":10,"after":["Shop_charge"],"call":"update","input":"${steps.Shop_charge}"},` +
		`{"name":"validate_2","line":10,"after":["send","update"],"call":"validate","input":{"send":"${steps.send}","update":"${steps.update}"}}],` +
		`"output":"${steps.validate_2}"}`
	if string(got) != want {
		t.Errorf("%s", got)
	}

	for _, c := range []struct {
		src, code string
		severity  lookup.Severity
	}{
		{"x = chain(a, 5)", "PY005", "error"},
		{"x = chain(a, auth=b)", "PY004", "error"},
		{"x = chain(a, triggers=t)", "PY005", "error"},
		{"x = chain(a, parallel())", "PY005", "error"},
		{"chain(a)", "PY008", "error"},
		{"x = [chain(a)]", "PY008", "error"},
		{"def f():\n  x = chain(a)", "PY008", "warning"},
	} {
		res, err := Analyzer{}.Analyze(t.Context(), fstest.MapFS{"app.py": {Data: []byte("from cactuskit import chain, parallel\n" + c.src)}}, ".")
		if err != nil || len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != c.code || res.Diagnostics[0].Severity != c.severity || !strings.Contains(res.Diagnostics[0].File, "app.py") {
			t.Errorf("%s: %v %v", c.src, res.Diagnostics, err)
		}
	}
}

func TestWorkflowInCode(t *testing.T) {
	src := "from cactuskit import cactuize\n@cactuize(workflow=True)\ndef order(id): ...\n@cactuize(workflow=False)\ndef plain(): ...\n"
	res, err := Analyzer{}.Analyze(t.Context(), fstest.MapFS{"app.py": {Data: []byte(src)}}, ".")
	if err != nil || len(res.Diagnostics) != 0 {
		t.Fatal(err, res.Diagnostics)
	}
	f := res.Functions()
	if s := f[0]; s.Workflow == nil || !s.Workflow.Code || s.Graph() || s.Entries[0].Params["method"] != "POST" || f[1].Workflow != nil {
		t.Errorf("%+v", f)
	}
}
