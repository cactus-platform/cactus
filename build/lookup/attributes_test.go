package lookup

import (
	"reflect"
	"strings"
	"testing"
)

type m = map[string]any

func TestAttributeKeysCanBeNestedDottedOrMixed(t *testing.T) {
	want := m{"mcpizer": m{"v1": m{"tool": true, "order": 2.0, "tags": []string{"a"}}}}
	for _, in := range []m{
		{"mcpizer": m{"v1": m{"tool": true, "order": 2, "tags": []any{"a"}}}},
		{"mcpizer.v1.tool": true, "mcpizer.v1.order": 2.0, "mcpizer.v1.tags": []any{"a"}},
		{"mcpizer.v1": m{"tool": true, "order": 2.0, "tags": []any{"a"}}},
		{"mcpizer": m{"v1.tool": true, "v1": m{"order": 2.0, "tool": true}}, "mcpizer.v1.tags": []any{"a"}},
	} {
		if got, err := NormalizeAttributes(in); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%v: %v %v", in, got, err)
		}
	}
	if got, err := NormalizeAttributes(nil); got != nil || err != nil {
		t.Errorf("%v %v", got, err)
	}
}

func TestAttributesThatMakeNoSense(t *testing.T) {
	for message, in := range map[string]m{
		"two values":   {"a.v1": m{"x": 1.0}, "a": m{"v1": m{"x": 2.0}}},
		"a value":      {"a.v1.tool": true, "a.v1.tool.name": "x"},
		"others below": {"a": m{"v1": m{"tool": m{"name": "x"}}}, "a.v1.tool": true},
		"names have":   {"a..b": true},
		"levels":       {"a.b.c.d.e.f": true},
		"reserved":     {"cactus.v1.x": true},
		"bytes":        {"a.b": strings.Repeat("x", 9000)},
		"list of text": {"a.b": []any{"x", 1.0}},
	} {
		if got, err := NormalizeAttributes(in); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%s: %v %v", message, got, err)
		}
	}
}

func TestMergeAttributes(t *testing.T) {
	base := m{"a": m{"v1": m{"x": 1.0, "y": 1.0}}, "b": "kept", "c": m{"only": true}}
	got := MergeAttributes(base, m{"a": m{"v1": m{"x": 2.0, "y": nil, "z": 3.0}}, "c": m{"only": nil}, "d": m{"new": nil}})
	if want := (m{"a": m{"v1": m{"x": 2.0, "z": 3.0}}, "b": "kept"}); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	if !reflect.DeepEqual(base["a"], m{"v1": m{"x": 1.0, "y": 1.0}}) {
		t.Error("the base was changed")
	}
}
