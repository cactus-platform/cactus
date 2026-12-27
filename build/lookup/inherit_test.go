package lookup

import (
	"reflect"
	"testing"
)

func TestInherit(t *testing.T) {
	c := Controller{
		Name: "Admin",
		Defaults: Spec{
			Prefix: "admin", Visibility: []string{"private"}, Scopes: []string{"a"}, Auth: "is_admin", Network: "cactus", Warm: 2, WarmDeclared: true,
			Resources: Resources{Memory: "1Gi", CPU: "1"}, Middlewares: []string{"log"}, Attributes: map[string]any{"a.b": 1, "team": "core"},
		},
		Children: []Spec{
			{Name: "Admin.plain"},
			{
				Name: "Admin.own", Visibility: []string{"project"}, Scopes: []string{}, Auth: "other", Network: "full", WarmDeclared: true,
				Resources: Resources{Memory: "2Gi"}, Middlewares: []string{"mine"}, Attributes: map[string]any{"a": map[string]any{"c": 2}, "team": "mine"},
			},
		},
	}
	if d := c.Inherit(); len(d) > 0 {
		t.Fatal(d)
	}
	plain, own := c.Children[0], c.Children[1]
	if plain.Prefix != "admin" || plain.Controller != "Admin" || plain.Visibility[0] != "private" || plain.Scopes[0] != "a" || plain.Auth != "is_admin" ||
		plain.Network != "cactus" || plain.Warm != 2 || plain.Resources.Memory != "1Gi" || plain.Middlewares[0] != "log" {
		t.Errorf("inherits everything: %+v", plain)
	}
	if own.Visibility[0] != "project" || len(own.Scopes) != 0 || own.Auth != "other" || own.Network != "full" || own.Warm != 0 ||
		own.Resources.Memory != "2Gi" || own.Resources.CPU != "1" {
		t.Errorf("its own values win, also empty ones: %+v", own)
	}
	if !reflect.DeepEqual(own.Middlewares, []string{"log", "mine"}) {
		t.Errorf("middlewares: %v", own.Middlewares)
	}
	want := map[string]any{"a": map[string]any{"b": 1.0, "c": 2.0}, "team": "mine"}
	if !reflect.DeepEqual(own.Attributes, want) {
		t.Errorf("attributes: %v", own.Attributes)
	}
	plain.Visibility[0] = "changed"
	if c.Defaults.Visibility[0] != "private" {
		t.Error("methods must not share their lists")
	}
}
