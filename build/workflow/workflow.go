// Package workflow reads the workflows that a project declares in files, and checks
// every workflow at deploy: a mistake must not wait until its step is reached.
package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/trigger"
)

// Dir is where the files are, below source.root.
const Dir = "workflows"

// MaxSteps is the largest number of steps that a file can have.
const MaxSteps = 1000

// Codes of the diagnostics.
const (
	CodeFile       = "WFL101" // a file that cannot be read
	CodeStep       = "WFL102" // a step that is not complete, or says too much
	CodeOrder      = "WFL103" // steps that wait for each other, or for one that does not exist
	CodeCall       = "WFL104" // a function that does not exist, or cannot be a step
	CodeExpression = "WFL105"
	CodeOption     = "WFL106" // an option that a workflow does not have
)

// file is the form of a workflow in YAML or JSON.
type file struct {
	Name        string    `yaml:"name"`
	Description string    `yaml:"description"`
	Visibility  list      `yaml:"visibility"`
	Triggers    []binding `yaml:"triggers"`
	OnSuccess   []binding `yaml:"on_success"`
	OnError     []binding `yaml:"on_error"`
	Steps       steps     `yaml:"steps"`
	Output      yaml.Node `yaml:"output"`
	ID          string    `yaml:"id"`
	RenamedFrom string    `yaml:"renamed_from"`
}

// list is a text or several.
type list []string

func (l *list) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*l = list{n.Value}
		return nil
	}
	return n.Decode((*[]string)(l))
}

// binding is written as one key: "http: POST /orders", "queue: mail", or with its
// parameters by name, "cron: { schedule: 0 3 * * *, timezone: Europe/Paris }".
type binding lookup.Binding

func (b *binding) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode || len(n.Content) != 2 {
		return fmt.Errorf("line %d: write one kind and its value, such as \"queue: mail\"", n.Line)
	}
	b.Kind, b.Params = n.Content[0].Value, map[string]string{}
	v := n.Content[1]
	if v.Kind == yaml.MappingNode {
		return v.Decode(&b.Params)
	}
	if v.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: %s takes a text", v.Line, b.Kind)
	}
	if b.Kind == trigger.HTTP {
		method, at, ok := strings.Cut(strings.TrimSpace(v.Value), " ")
		if !ok {
			return fmt.Errorf("line %d: write a method and a path, such as \"http: POST /\"", v.Line)
		}
		b.Params["method"], b.Params["path"] = strings.ToUpper(method), strings.TrimSpace(at)
		return nil
	}
	name := "name"
	if k, ok := trigger.Find(b.Kind); ok && len(k.Params) > 0 {
		name = k.Params[0].Name
	}
	b.Params[name] = v.Value
	return nil
}

// steps keep the order of the file.
type steps []lookup.Step

func (s *steps) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: steps are written by name", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		name, body := n.Content[i], n.Content[i+1]
		if slices.ContainsFunc(*s, func(x lookup.Step) bool { return x.Name == name.Value }) {
			return fmt.Errorf("line %d: there are two steps %q", name.Line, name.Value)
		}
		var in struct {
			After   list      `yaml:"after"`
			If      string    `yaml:"if"`
			Call    string    `yaml:"call"`
			Input   yaml.Node `yaml:"input"`
			Retries *int      `yaml:"retries"`
			OnError string    `yaml:"on_error"`
			WaitFor *struct {
				Event   string `yaml:"event"`
				Timeout string `yaml:"timeout"`
			} `yaml:"wait_for"`
		}
		if err := strict(body, &in); err != nil {
			return err
		}
		out := lookup.Step{Name: name.Value, Line: name.Line, After: in.After, If: unwrap(in.If), Call: in.Call, Retries: in.Retries, OnError: in.OnError}
		var err error
		if out.Input, err = asJSON(in.Input); err != nil {
			return err
		}
		if in.WaitFor != nil {
			out.WaitFor = &lookup.WaitFor{Event: in.WaitFor.Event, Timeout: in.WaitFor.Timeout}
		}
		*s = append(*s, out)
	}
	return nil
}

// strict decodes a node and refuses fields that do not exist, which yaml.Node.Decode
// does not.
func strict(n *yaml.Node, into any) error {
	known := map[string]bool{"after": true, "if": true, "call": true, "input": true, "retries": true, "on_error": true, "wait_for": true}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: a step has fields such as call", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		if !known[k.Value] {
			return fmt.Errorf("line %d: a step has no field %q", k.Line, k.Value)
		}
		if k.Value == "wait_for" && n.Content[i+1].Kind == yaml.MappingNode {
			for j := 0; j+1 < len(n.Content[i+1].Content); j += 2 {
				if f := n.Content[i+1].Content[j]; f.Value != "event" && f.Value != "timeout" {
					return fmt.Errorf("line %d: wait_for has no field %q", f.Line, f.Value)
				}
			}
		}
	}
	return n.Decode(into)
}

// unwrap accepts "${...}" where only an expression can be.
func unwrap(expr string) string {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "${") && closing(expr[2:]) == len(expr)-3 {
		return strings.TrimSpace(expr[2 : len(expr)-1])
	}
	return expr
}

func asJSON(n yaml.Node) (json.RawMessage, error) {
	if n.IsZero() {
		return nil, nil
	}
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("line %d: this has no JSON form: %w", n.Line, err)
	}
	return b, nil
}

// Find reads the workflows of a project from its files. root is source.root.
func Find(fsys fs.FS, root string) ([]lookup.Spec, []lookup.Diagnostic, error) {
	entries, err := fs.ReadDir(fsys, path.Join(root, Dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var out []lookup.Spec
	var diags []lookup.Diagnostic
	for _, e := range entries {
		if e.IsDir() || !slices.Contains([]string{".yaml", ".yml", ".json"}, path.Ext(e.Name())) {
			continue
		}
		name := path.Join(Dir, e.Name()) // as the analyzers name files
		data, err := fs.ReadFile(fsys, path.Join(root, name))
		if err != nil {
			return nil, nil, err
		}
		s, err := parse(name, data)
		if err != nil {
			line, message := lineOf(err)
			diags = append(diags, lookup.Diagnostic{Severity: lookup.SeverityError, Code: CodeFile, File: name, Line: line, Message: message})
			continue
		}
		out = append(out, s)
	}
	return out, diags, nil
}

var atLine = regexp.MustCompile(`(?s)^(?:yaml: )?(?:unmarshal errors:\s*)?line (\d+): (.*)$`)

func lineOf(err error) (int, string) {
	if m := atLine.FindStringSubmatch(err.Error()); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, m[2]
	}
	return 0, err.Error()
}

func parse(name string, data []byte) (lookup.Spec, error) {
	d := yaml.NewDecoder(bytes.NewReader(data)) // JSON is YAML too
	d.KnownFields(true)
	var f file
	if err := d.Decode(&f); err != nil {
		return lookup.Spec{}, err
	}
	if f.Name == "" {
		f.Name = strings.TrimSuffix(path.Base(name), path.Ext(name))
	}
	output, err := asJSON(f.Output)
	if err != nil {
		return lookup.Spec{}, err
	}
	bindings := func(in []binding) []lookup.Binding {
		var out []lookup.Binding
		for _, b := range in {
			out = append(out, lookup.Binding(b))
		}
		return out
	}
	s := lookup.Spec{
		Name: f.Name, File: name, Line: 1, Description: f.Description, Visibility: f.Visibility, Args: []lookup.Param{}, ID: f.ID, RenamedFrom: f.RenamedFrom,
		Entries: append([]lookup.Binding{}, bindings(f.Triggers)...), OnSuccess: bindings(f.OnSuccess), OnError: bindings(f.OnError),
		Workflow: &lookup.Workflow{Steps: f.Steps, Output: output},
	}
	return s, nil
}

var (
	functionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
	stepName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	eventName    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// reserved words of the expressions cannot follow a dot.
var reserved = []string{"as", "break", "const", "continue", "else", "false", "for", "function", "if", "import", "in", "let", "loop", "namespace", "null",
	"package", "return", "true", "var", "void", "while"}

// Duration reads a time limit: that of Go, and days, such as 3d.
func Duration(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.ParseFloat(days, 64); err == nil && n > 0 && n <= 3650 {
			return time.Duration(n * 24 * float64(time.Hour)), nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is not a duration such as 90s, 2h or 3d", s)
	}
	return d, nil
}

// Check completes the workflows among the functions of a project, and reports what is
// wrong with them. It must see every function: steps call them by name.
func Check(specs []lookup.Spec) []lookup.Diagnostic {
	functions := map[string]*lookup.Spec{}
	for i := range specs {
		if functions[specs[i].Name] == nil {
			functions[specs[i].Name] = &specs[i]
		}
	}
	var out []lookup.Diagnostic
	for i := range specs {
		s := &specs[i]
		if s.Workflow == nil {
			continue
		}
		c := &check{spec: s, functions: functions}
		c.options()
		if !s.Workflow.Code {
			if !functionName.MatchString(s.Name) {
				c.report(CodeFile, 0, "the name of a workflow has letters, digits, _ and -")
			}
			if functions[s.Name] != s {
				c.report(CodeFile, 0, "%s has the same name", functions[s.Name].File)
			}
			c.steps()
		}
		out = append(out, c.out...)
	}
	return out
}

type check struct {
	spec      *lookup.Spec
	functions map[string]*lookup.Spec
	out       []lookup.Diagnostic
}

func (c *check) report(code string, line int, format string, args ...any) {
	if line == 0 {
		line = c.spec.Line
	}
	c.out = append(c.out, lookup.Diagnostic{Severity: lookup.SeverityError, Code: code, File: c.spec.File, Line: line, Message: c.spec.Name + ": " + fmt.Sprintf(format, args...)})
}

// options refuses what is about a call that someone waits for.
func (c *check) options() {
	s := c.spec
	if s.Auth != "" {
		c.report(CodeOption, 0, "auth does not run for a workflow, which nobody waits for: use visibility to choose who may start it")
	}
	if len(s.Middlewares) > 0 {
		c.report(CodeOption, 0, "middlewares do not run for a workflow, which nobody waits for")
	}
	if s.Cache != "" {
		c.report(CodeOption, 0, "the answer of a workflow is the id of its Run, which cannot be cached")
	}
	if slices.ContainsFunc(s.Entries, func(b lookup.Binding) bool {
		return b.Kind == trigger.WebSocket || b.Params["request"] == "raw"
	}) {
		c.report(CodeOption, 0, "a workflow takes an input, not a request or a WebSocket")
	}
}

func (c *check) steps() {
	w := c.spec.Workflow
	if len(w.Steps) == 0 {
		c.report(CodeStep, 0, "a workflow has at least one step")
		return
	}
	if len(w.Steps) > MaxSteps {
		c.report(CodeStep, 0, "%d steps are more than %d", len(w.Steps), MaxSteps)
		return
	}
	names := map[string]*lookup.Step{}
	for i := range w.Steps {
		names[w.Steps[i].Name] = &w.Steps[i]
	}
	handlers := map[string][]string{} // step -> those whose errors it handles
	for i := range w.Steps {
		c.step(&w.Steps[i])
		if h := w.Steps[i].OnError; h != "" {
			handlers[h] = append(handlers[h], w.Steps[i].Name)
		}
	}
	for _, s := range w.Steps {
		for _, a := range append(slices.Clone(s.After), s.OnError) {
			if a != "" && names[a] == nil {
				c.report(CodeOrder, s.Line, "%s: there is no step %q", s.Name, a)
			}
		}
		if len(handlers[s.Name]) > 0 && len(s.After) > 0 {
			c.report(CodeOrder, s.Line, "%s runs when %s fails, so it cannot have an after of its own", s.Name, strings.Join(handlers[s.Name], " or "))
		}
	}
	if lookup.HasErrors(c.out) {
		return // what follows would only repeat it
	}

	// before are the steps that come earlier in every case. Going through them in
	// order also finds circles.
	before := map[string][]string{}
	done, open := map[string]bool{}, map[string]bool{}
	var visit func(name string) bool
	visit = func(name string) bool {
		if done[name] {
			return true
		}
		if open[name] {
			return false
		}
		open[name] = true
		for _, from := range append(slices.Clone(names[name].After), handlers[name]...) {
			if !visit(from) {
				return false
			}
			before[name] = append(before[name], before[from]...)
			if !slices.Contains(handlers[name], from) { // it failed, so it has no result
				before[name] = append(before[name], from)
			}
		}
		slices.Sort(before[name])
		before[name] = slices.Compact(before[name])
		done[name] = true
		return true
	}
	for _, s := range w.Steps {
		if !visit(s.Name) {
			c.report(CodeOrder, s.Line, "%s waits for itself, through the steps in between", s.Name)
			return
		}
	}
	for _, s := range w.Steps {
		where := s.Name
		if s.If != "" {
			c.expression(s.Line, where+": if", s.If, before[s.Name], len(handlers[s.Name]) > 0, true)
		}
		c.value(s.Line, where+": input", s.Input, before[s.Name], len(handlers[s.Name]) > 0)
	}
	var all []string
	for name := range names {
		all = append(all, name)
	}
	c.value(0, "output", w.Output, all, false)
}

func (c *check) step(s *lookup.Step) {
	bad := func(code, format string, args ...any) { c.report(code, s.Line, s.Name+": "+format, args...) }
	if !stepName.MatchString(s.Name) || slices.Contains(reserved, s.Name) {
		c.report(CodeStep, s.Line, "%q cannot be the name of a step: use letters, digits and _, so that expressions can say steps.<name>", s.Name)
	}
	switch {
	case (s.Call == "") == (s.WaitFor == nil):
		bad(CodeStep, "a step has either call or wait_for")
	case s.WaitFor != nil:
		if !eventName.MatchString(s.WaitFor.Event) {
			bad(CodeStep, "wait_for needs the name of an event, with letters, digits, _, - and .")
		}
		if s.WaitFor.Timeout != "" {
			if _, err := Duration(s.WaitFor.Timeout); err != nil {
				bad(CodeStep, "wait_for: timeout: %v", err)
			}
		}
		if s.Input != nil || s.Retries != nil {
			bad(CodeStep, "input and retries are for steps that call a function")
		}
	default:
		if s.Retries != nil && (*s.Retries < 0 || *s.Retries > trigger.MaxRetries) {
			bad(CodeStep, "retries is a number from 0 to %d", trigger.MaxRetries)
		}
		if problem := c.callable(s.Call); problem != "" {
			bad(CodeCall, "%s", problem)
		} else if f := c.functions[s.Call]; s.Retries == nil {
			s.Retries = f.Retries
		}
		if s.Input != nil && s.Input[0] != '{' && s.Input[0] != '"' {
			bad(CodeStep, "input is an object, or an ${expression}")
		}
	}
	if s.OnError == s.Name {
		bad(CodeOrder, "it cannot handle its own error")
	}
}

func (c *check) callable(name string) string {
	f := c.functions[name]
	switch {
	case f == nil:
		return fmt.Sprintf("the project has no function %q", name)
	case f.Workflow != nil:
		return fmt.Sprintf("%s is a workflow, which cannot be a step yet", name)
	case slices.ContainsFunc(f.Entries, func(b lookup.Binding) bool { return b.Kind == trigger.WebSocket }):
		return fmt.Sprintf("%s serves WebSockets, and takes no input", name)
	case trigger.NeedsRequest(*f):
		return fmt.Sprintf("%s needs a request, for its middlewares or itself", name)
	}
	return ""
}

func (c *check) value(line int, where string, raw json.RawMessage, known []string, failed bool) {
	v, err := decode(raw)
	if err == nil {
		err = expressions(v, func(expr string) error {
			c.expression(line, where, expr, known, failed, false)
			return nil
		})
	}
	if err != nil {
		c.report(CodeExpression, line, "%s: %v", where, err)
	}
}

func (c *check) expression(line int, where, expr string, known []string, failed, yesOrNo bool) {
	a, err := compile(expr)
	if err != nil {
		c.report(CodeExpression, line, "%s: %v", where, err)
		return
	}
	if t := a.OutputType().String(); yesOrNo && t != "bool" && t != "dyn" {
		c.report(CodeExpression, line, "%s: %s is not true or false", where, expr)
	}
	steps, usesError, err := uses(a)
	if err != nil {
		c.report(CodeExpression, line, "%s: %v", where, err)
	}
	if usesError && !failed {
		c.report(CodeExpression, line, "%s: error is for a step that an on_error names", where)
	}
	for _, name := range steps {
		if !slices.Contains(known, name) {
			c.report(CodeExpression, line, "%s: the result of %s may not be there yet: this does not come after such a step", where, name)
		}
	}
}
