package workflow

import (
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/lookup"
)

const order = `
name: order
visibility: project
triggers:
  - http: POST /orders
  - queue: orders
  - cron: { schedule: "0 3 * * *", timezone: Europe/Paris }
on_error:
  - queue: alerts
steps:
  charge:
    call: charge
    input: { id: "${input.order_id}", note: "for ${input.order_id}" }
    retries: 3
  approval:
    after: charge
    if: "input.amount > 1000"
    wait_for: { event: approval, timeout: 3d }
  ship:
    after: [approval]
    call: Shop.ship
    on_error: refund
  refund:
    call: refund
    input: { payment: "${steps.charge.id}", why: "${error.message}" }
output: { payment: "${steps.charge.id}" }
`

func project() []lookup.Spec {
	two := 2
	http := []lookup.Binding{{Kind: "http", Params: map[string]string{"method": "GET", "path": "/"}}}
	return []lookup.Spec{{Name: "charge", Entries: http}, {Name: "Shop.ship", Retries: &two}, {Name: "refund"},
		{Name: "chat", Entries: []lookup.Binding{{Kind: "websocket"}}}, {Name: "logged", Middlewares: []string{"log"}}}
}

func TestFind(t *testing.T) {
	specs, diags, err := Find(fstest.MapFS{"src/workflows/order.yaml": {Data: []byte(order)}, "src/workflows/README.md": {Data: []byte("x")},
		"src/workflows/tiny.json": {Data: []byte(`{"steps": {"one": {"call": "charge"}}}`)}}, "src")
	if err != nil || len(diags) != 0 || len(specs) != 2 || specs[1].Name != "tiny" || specs[0].File != "workflows/order.yaml" {
		t.Fatal(specs, diags, err)
	}
	s := specs[0]
	if len(s.Entries) != 3 || s.Entries[0].Params["method"] != "POST" || s.Entries[0].Params["path"] != "/orders" || s.Entries[1].Params["name"] != "orders" ||
		s.Entries[2].Params["timezone"] != "Europe/Paris" || s.OnError[0].Params["name"] != "alerts" || !slices.Equal(s.Visibility, []string{"project"}) {
		t.Errorf("%+v", s)
	}
	all := append(project(), specs...)
	if diags := Check(all); len(diags) != 0 {
		t.Fatal(diags)
	}
	steps := all[5].Workflow.Steps
	if len(steps) != 4 || steps[0].Name != "charge" || *steps[0].Retries != 3 || steps[1].WaitFor.Timeout != "3d" || *steps[2].Retries != 2 || steps[3].Retries != nil {
		t.Errorf("a step without retries has those of its function: %+v", steps)
	}
}

func TestMistakes(t *testing.T) {
	for _, c := range []struct{ name, file, code, says string }{
		{"no file at all", "", CodeFile, "EOF"},
		{"an unknown field", "stepz: {}", CodeFile, "stepz"},
		{"an unknown field of a step", "steps: {a: {cal: charge}}", CodeFile, `no field "cal"`},
		{"an unknown field of a wait", "steps: {a: {wait_for: {evnt: x}}}", CodeFile, `no field "evnt"`},
		{"a trigger without a path", "triggers: [{http: POST}]\nsteps: {a: {call: charge}}", CodeFile, "method and a path"},
		{"twice the same step", "steps:\n  a: {call: charge}\n  a: {call: charge}", CodeFile, "two steps"},
		{"the name of a function", "name: charge\nsteps: {a: {call: refund}}", CodeFile, "same name"},
		{"no steps", "name: x", CodeStep, "at least one"},
		{"neither call nor wait", "steps: {a: {after: b}, b: {call: charge}}", CodeStep, "either call or wait_for"},
		{"both", "steps: {a: {call: charge, wait_for: {event: x}}}", CodeStep, "either call or wait_for"},
		{"a name that expressions cannot say", "steps: {a-b: {call: charge}}", CodeStep, "steps.<name>"},
		{"a word of the language", "steps: {in: {call: charge}}", CodeStep, "steps.<name>"},
		{"a bad time", "steps: {a: {wait_for: {event: x, timeout: soon}}}", CodeStep, "duration"},
		{"too many retries", "steps: {a: {call: charge, retries: 1000}}", CodeStep, "0 to 100"},
		{"an input that is a list", "steps: {a: {call: charge, input: [1]}}", CodeStep, "object"},
		{"no such step", "steps: {a: {call: charge, after: b}}", CodeOrder, `no step "b"`},
		{"a circle", "steps: {a: {call: charge, after: c}, b: {call: charge, after: a}, c: {call: charge, after: b}}", CodeOrder, "waits for itself"},
		{"a circle through an error", "steps: {a: {call: charge, after: c, on_error: b}, b: {call: charge}, c: {call: charge, after: b}}", CodeOrder, "waits for itself"},
		{"a handler that also waits", "steps: {a: {call: charge, on_error: b}, b: {call: charge, after: a}}", CodeOrder, "after of its own"},
		{"no such function", "steps: {a: {call: nope}}", CodeCall, `no function "nope"`},
		{"a WebSocket", "steps: {a: {call: chat}}", CodeCall, "WebSockets"},
		{"middlewares", "steps: {a: {call: logged}}", CodeCall, "needs a request"},
		{"itself", "name: me\nsteps: {a: {call: me}}", CodeCall, "is a workflow"},
		{"half an expression", `steps: {a: {call: charge, input: {x: "${input.id"}}}`, CodeExpression, "closing }"},
		{"not the language", `steps: {a: {call: charge, if: "input.x >"}}`, CodeExpression, "Syntax error"},
		{"an if that is a number", `steps: {a: {call: charge, if: "1 + 1"}}`, CodeExpression, "not true or false"},
		{"a result that is not there", `steps: {a: {call: charge}, b: {call: charge, input: {x: "${steps.a.id}"}}}`, CodeExpression, "may not be there"},
		{"the result of what failed", `steps: {a: {call: charge, on_error: b}, b: {call: charge, input: {x: "${steps.a}"}}}`, CodeExpression, "may not be there"},
		{"an error without one", `steps: {a: {call: charge, input: {x: "${error.code}"}}}`, CodeExpression, "on_error names"},
		{"all steps at once", `steps: {a: {call: charge}, b: {after: a, call: charge, input: {x: "${steps}"}}}`, CodeExpression, "steps.<name>"},
		{"an output of nothing", "steps: {a: {call: charge}}\noutput: ${steps.b}", CodeExpression, "may not be there"},
	} {
		specs, diags, err := Find(fstest.MapFS{"workflows/w.yaml": {Data: []byte(c.file)}}, ".")
		if err != nil {
			t.Fatal(err)
		}
		if len(diags) == 0 {
			diags = Check(append(project(), specs...))
		}
		if len(diags) != 1 || diags[0].Code != c.code || !strings.Contains(diags[0].Message, c.says) || diags[0].File != "workflows/w.yaml" {
			t.Errorf("%s: %v", c.name, diags)
		}
	}
}

func TestOptionsOfCode(t *testing.T) {
	s := lookup.Spec{Name: "w", Auth: "check", Cache: "5m", Middlewares: []string{"log"}, Workflow: &lookup.Workflow{Code: true}}
	if diags := Check([]lookup.Spec{s}); len(diags) != 3 || diags[0].Code != CodeOption {
		t.Error(diags)
	}
	if diags := Check([]lookup.Spec{{Name: "w", Workflow: &lookup.Workflow{Code: true}}}); len(diags) != 0 {
		t.Error(diags)
	}
}

// The example of the guide, and what the smoke test deploys.
func TestDocumented(t *testing.T) {
	guide, err := os.ReadFile("../../docs/workflows.md")
	if err != nil {
		t.Fatal(err)
	}
	_, example, _ := strings.Cut(string(guide), "```yaml\n")
	example, _, _ = strings.Cut(example, "```")
	smoke, err := os.ReadFile("../../devtools/smoke/runs/workflows/approve.yaml")
	if err != nil {
		t.Fatal(err)
	}
	specs, diags, err := Find(fstest.MapFS{"workflows/process-order.yaml": {Data: []byte(example)}, "workflows/approve.yaml": {Data: smoke}}, ".")
	if err != nil || len(specs) != 2 {
		t.Fatal(diags, err)
	}
	if diags := Check(append(specs, lookup.Spec{Name: "charge"}, lookup.Spec{Name: "Orders.ship"}, lookup.Spec{Name: "refund"}, lookup.Spec{Name: "send"})); len(diags) != 0 {
		t.Error(diags)
	}
}
