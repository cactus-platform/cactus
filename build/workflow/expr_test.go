package workflow

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestExpressions(t *testing.T) {
	raw, err := os.ReadFile("testdata/expressions.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vars  json.RawMessage
		Cases []struct {
			Value, Want json.RawMessage
			Error       string
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	vars, err := decode(file.Vars)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range file.Cases {
		value, _ := decode(c.Value)
		got, err := fill(value, vars.(map[string]any))
		if c.Error != "" {
			if err == nil || !strings.Contains(err.Error(), c.Error) {
				t.Errorf("%s: %v %v", c.Value, got, err)
			}
			continue
		}
		want, _ := decode(c.Want)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %#v %v", c.Value, got, err)
		}
	}
}
