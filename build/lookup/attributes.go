package lookup

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// Limits of the attributes of one function.
const (
	maxAttributeDepth = 5
	maxAttributeBytes = 8 << 10
)

var attributeName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// NormalizeAttributes returns attributes in their nested form. A dot in a key
// means one level down, so nested, dotted and mixed keys are the same thing.
// Nil values are kept: in cactus.yaml they remove an attribute of the code.
func NormalizeAttributes(in map[string]any) (map[string]any, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := map[string]any{}
	if err := putAttributes(out, nil, in); err != nil {
		return nil, err
	}
	if _, ok := out["cactus"]; ok {
		return nil, fmt.Errorf(`attributes under "cactus" are reserved for the platform`)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("attributes: %w", err)
	}
	if len(b) > maxAttributeBytes {
		return nil, fmt.Errorf("attributes take %d bytes, more than %d", len(b), maxAttributeBytes)
	}
	return out, nil
}

func putAttributes(root map[string]any, at []string, in map[string]any) error {
	for _, key := range slices.Sorted(maps.Keys(in)) {
		path := append(slices.Clone(at), strings.Split(key, ".")...)
		for _, name := range path {
			if !attributeName.MatchString(name) {
				return fmt.Errorf("attribute %q: names have letters, digits, _ and -", strings.Join(path, "."))
			}
		}
		if len(path) > maxAttributeDepth {
			return fmt.Errorf("attribute %s has more than %d levels", strings.Join(path, "."), maxAttributeDepth)
		}
		if group, ok := in[key].(map[string]any); ok {
			if err := putAttributes(root, path, group); err != nil {
				return err
			}
			continue
		}
		value, err := attributeValue(in[key])
		if err != nil {
			return fmt.Errorf("attribute %s %w", strings.Join(path, "."), err)
		}
		if err := putAttribute(root, path, value); err != nil {
			return err
		}
	}
	return nil
}

func putAttribute(root map[string]any, path []string, value any) error {
	full := strings.Join(path, ".")
	at := root
	for i, name := range path[:len(path)-1] {
		next, exists := at[name]
		if !exists {
			next = map[string]any{}
			at[name] = next
		}
		group, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("attribute %s is a value, so %s cannot be set below it", strings.Join(path[:i+1], "."), full)
		}
		at = group
	}
	last := path[len(path)-1]
	if other, exists := at[last]; exists {
		if _, group := other.(map[string]any); group {
			return fmt.Errorf("attribute %s has others below it, so it cannot be a value itself", full)
		}
		if !reflect.DeepEqual(other, value) {
			return fmt.Errorf("attribute %s has two values: %v and %v", full, other, value)
		}
	}
	at[last] = value
	return nil
}

// attributeValue accepts what every language can write. Numbers become float64,
// as they are after a trip through JSON.
func attributeValue(v any) (any, error) {
	switch v := v.(type) {
	case nil, string, bool, float64:
		return v, nil
	case int:
		return float64(v), nil
	case []string:
		return v, nil
	case []any:
		out := make([]string, len(v))
		for i, x := range v {
			s, ok := x.(string)
			if !ok {
				return nil, fmt.Errorf("must be a list of text, not of %T", x)
			}
			out[i] = s
		}
		return out, nil
	}
	return nil, fmt.Errorf("cannot be a %T", v)
}

// MergeAttributes puts over on top of base, both normalized, key by key at every
// level. A nil value removes what is there.
func MergeAttributes(base, over map[string]any) map[string]any {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range over {
		group, isGroup := v.(map[string]any)
		below, _ := out[k].(map[string]any)
		switch {
		case v == nil:
			delete(out, k)
			continue
		case isGroup:
			v = MergeAttributes(below, group)
		}
		if g, ok := v.(map[string]any); ok && len(g) == 0 {
			delete(out, k)
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
