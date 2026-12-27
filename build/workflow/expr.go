package workflow

// This file is the same in the scheduler (internal/workflow/expr.go), and so is
// testdata/expressions.json: the deploy checks what the scheduler evaluates.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

// What an expression can use.
const (
	varInput = "input" // of the workflow
	varSteps = "steps" // results by the name of the step, null for one that did not run
	varError = "error" // only in a step that an on_error starts
	varRun   = "run"   // its id
)

// An expression may cost this much, which is plenty for data of a megabyte, and take
// this long. Without a limit one could keep the scheduler busy for ever.
const (
	maxCost = 1_000_000
	maxTime = time.Second
	maxExpr = 4096
)

var env = func() *cel.Env {
	e, err := cel.NewEnv(cel.Variable(varInput, cel.DynType), cel.Variable(varSteps, cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable(varError, cel.DynType), cel.Variable(varRun, cel.DynType))
	if err != nil {
		panic(err)
	}
	return e
}()

func compile(expr string) (*cel.Ast, error) {
	if len(expr) > maxExpr {
		return nil, fmt.Errorf("the expression is longer than %d characters", maxExpr)
	}
	a, issues := env.Compile(expr)
	if issues != nil && issues.Err() != nil {
		e := issues.Errors()[0]
		return nil, fmt.Errorf("%s (at character %d of %s)", e.Message, e.Location.Column()+1, expr)
	}
	return a, nil
}

// uses returns the steps whose results an expression reads, and whether it reads the error.
func uses(a *cel.Ast) (steps []string, err bool, problem error) {
	root := ast.NavigateAST(a.NativeRep())
	for _, e := range ast.MatchDescendants(root, func(e ast.NavigableExpr) bool { return e.Kind() == ast.IdentKind }) {
		switch e.AsIdent() {
		case varError:
			err = true
		case varSteps:
			parent, ok := e.Parent()
			if !ok || parent.Kind() != ast.SelectKind {
				return nil, false, errors.New("steps is used as steps.<name>")
			}
			if name := parent.AsSelect().FieldName(); !slices.Contains(steps, name) {
				steps = append(steps, name)
			}
		}
	}
	return steps, err, nil
}

// evaluate returns the value of an expression as JSON has it. Integers stay integers.
func evaluate(expr string, vars map[string]any) (any, error) {
	a, err := compile(expr)
	if err != nil {
		return nil, err
	}
	p, err := env.Program(a, cel.CostLimit(maxCost), cel.InterruptCheckFrequency(1000))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), maxTime)
	defer cancel()
	v, _, err := p.ContextEval(ctx, vars)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", expr, err)
	}
	out, err := native(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", expr, err)
	}
	return out, nil
}

func native(v ref.Val) (any, error) {
	switch x := v.(type) {
	case types.Null:
		return nil, nil
	case types.Bool, types.Int, types.Uint, types.Double, types.String:
		return v.Value(), nil
	case traits.Mapper:
		out := map[string]any{}
		for it := x.Iterator(); it.HasNext() == types.True; {
			k := it.Next()
			name, ok := k.Value().(string)
			if !ok {
				return nil, errors.New("the keys of an object are text")
			}
			value, err := native(x.Get(k))
			if err != nil {
				return nil, err
			}
			out[name] = value
		}
		return out, nil
	case traits.Lister:
		out := []any{}
		for it := x.Iterator(); it.HasNext() == types.True; {
			value, err := native(it.Next())
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		return out, nil
	}
	return nil, fmt.Errorf("a %s has no JSON form: use string(...)", v.Type().TypeName())
}

// decode reads JSON so that whole numbers are integers in expressions.
func decode(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return whole(v), nil
}

func whole(v any) any {
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		f, _ := x.Float64()
		return f
	case map[string]any:
		for k := range x {
			x[k] = whole(x[k])
		}
	case []any:
		for i := range x {
			x[i] = whole(x[i])
		}
	}
	return v
}

// part is a piece of a text: written as it is, or an expression.
type part struct {
	text string
	expr bool
}

// split finds the ${...} of a text. $${ stands for a ${ that is no expression.
func split(s string) ([]part, error) {
	var out []part
	var text strings.Builder
	for len(s) > 0 {
		switch {
		case strings.HasPrefix(s, "$${"):
			text.WriteString("${")
			s = s[3:]
		case strings.HasPrefix(s, "${"):
			n := closing(s[2:])
			if n < 0 {
				return nil, fmt.Errorf("%q has no closing }", s)
			}
			if text.Len() > 0 {
				out = append(out, part{text: text.String()})
				text.Reset()
			}
			out = append(out, part{text: strings.TrimSpace(s[2 : 2+n]), expr: true})
			s = s[3+n:]
		default:
			text.WriteByte(s[0])
			s = s[1:]
		}
	}
	if text.Len() > 0 || len(out) == 0 {
		out = append(out, part{text: text.String()})
	}
	return out, nil
}

// closing finds the } that ends an expression: not one in a text or of an object.
func closing(s string) int {
	depth, quote := 0, byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0 && c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '{':
			depth++
		case c == '}':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

// expressions calls visit with every expression in a value.
func expressions(v any, visit func(expr string) error) error {
	switch x := v.(type) {
	case string:
		parts, err := split(x)
		if err != nil {
			return err
		}
		for _, p := range parts {
			if p.expr {
				if err := visit(p.text); err != nil {
					return err
				}
			}
		}
	case map[string]any:
		for _, item := range x {
			if err := expressions(item, visit); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range x {
			if err := expressions(item, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

// fill replaces the expressions in a value. A text that is one expression becomes its
// value, whatever its type. In a longer text the value is written out.
func fill(v any, vars map[string]any) (any, error) {
	switch x := v.(type) {
	case string:
		parts, err := split(x)
		if err != nil {
			return nil, err
		}
		if len(parts) == 1 && parts[0].expr {
			return evaluate(parts[0].text, vars)
		}
		var b strings.Builder
		for _, p := range parts {
			if !p.expr {
				b.WriteString(p.text)
				continue
			}
			value, err := evaluate(p.text, vars)
			if err != nil {
				return nil, err
			}
			if s, ok := value.(string); ok {
				b.WriteString(s)
				continue
			}
			j, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			b.Write(j)
		}
		return b.String(), nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			value, err := fill(item, vars)
			if err != nil {
				return nil, err
			}
			out[k] = value
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			value, err := fill(item, vars)
			if err != nil {
				return nil, err
			}
			out[i] = value
		}
		return out, nil
	}
	return v, nil
}
