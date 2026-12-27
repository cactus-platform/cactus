package access

import (
	"errors"
	"strings"
	"testing"
)

func pattern(t *testing.T, s string) Pattern {
	t.Helper()
	p, err := ParsePattern(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func grants(t *testing.T, own string, scopes ...string) []Grant {
	t.Helper()
	var out []Grant
	for _, s := range scopes {
		g, err := ParseScope(s, pattern(t, own))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

func visibility(t *testing.T, items ...string) Visibility {
	t.Helper()
	v, err := ParseVisibility(items)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func at(s string) Resource {
	var parts [3]string
	copy(parts[:], strings.Split(s, "/"))
	return Resource{parts[0], parts[1], parts[2]}
}

func TestPatterns(t *testing.T) {
	cases := []struct {
		pattern   string
		completed string
		matches   []string
		misses    []string
	}{
		{"*", "*/*/*", []string{"a/prod/f", "b/dev/g"}, nil},
		{"**", "*/*/*", []string{"a/prod/f"}, nil},
		{"v1", "v1/*/*", []string{"v1/prod/f"}, []string{"v2/prod/f"}},
		{"v1/*", "v1/*/*", []string{"v1/prod/f", "v1/dev/g"}, []string{"v2/prod/f", "v10/prod/f"}},
		{"v1/**", "v1/*/*", []string{"v1/prod/f"}, []string{"v2/prod/f"}},
		{"**/prod", "*/prod/*", []string{"a/prod/f"}, []string{"a/dev/prod", "prod/dev/f"}},
		{"v1/prod/*", "v1/prod/*", []string{"v1/prod/f"}, []string{"v1/dev/f"}},
		{"*/prod/mcp", "*/prod/mcp", []string{"a/prod/mcp"}, []string{"a/prod/f", "a/dev/mcp"}},
		{"v1/prod/Orders.create", "v1/prod/Orders.create", []string{"v1/prod/Orders.create"}, []string{"v1/prod/Orders"}},
	}
	for _, c := range cases {
		p := pattern(t, c.pattern)
		if p.String() != c.completed {
			t.Errorf("%s: completed as %s, want %s", c.pattern, p, c.completed)
		}
		for _, r := range c.matches {
			if !p.Covers(at(r)) {
				t.Errorf("%s must match %s", c.pattern, r)
			}
		}
		for _, r := range c.misses {
			if p.Covers(at(r)) {
				t.Errorf("%s must not match %s", c.pattern, r)
			}
		}
	}
	for _, bad := range []string{"", "/", "a//f", "a/pr*", "pre*/prod", "a/b/c/d", "a/**/f", "***"} {
		if p, err := ParsePattern(bad); err == nil {
			t.Errorf("%q was read as %s", bad, p)
		}
	}
}

func TestAPartOfAResourceIsNotTheWhole(t *testing.T) {
	p := pattern(t, "a/prod")
	if p.Covers(at("a")) || p.Covers(Resource{}) || !p.Covers(at("a/prod")) {
		t.Error("rights on an environment are not rights on its project")
	}
	if !p.Touches(at("a")) || p.Touches(at("b")) {
		t.Error("an environment touches its own project only")
	}
	if InProject("a").Covers(Resource{}) || !Anywhere.Covers(Resource{}) {
		t.Error("only a pattern matching everything covers the platform")
	}
}

func TestResolveUsesPermanentIDs(t *testing.T) {
	id := func(name string) (string, error) {
		if name == "shop" {
			return "id-1", nil
		}
		return "", errors.New("no such project")
	}
	if p, err := pattern(t, "shop/prod").Resolve(id); err != nil || p.Project != "id-1" {
		t.Errorf("%s %v", p, err)
	}
	if p, err := pattern(t, "**/prod").Resolve(id); err != nil || p.Project != wildcard {
		t.Errorf("%s %v", p, err)
	}
	if _, err := visibility(t, "gone/*").Resolve(id); err == nil {
		t.Error("an unknown project must be an error")
	}
}

func TestVisibilityWords(t *testing.T) {
	if !visibility(t).Public || !visibility(t, "public").Public {
		t.Error("public is the default")
	}
	if v := visibility(t, "private"); v.Public || v.Project || len(v.Callers) != 0 {
		t.Errorf("%+v", v)
	}
	if v := visibility(t, "project", "mcpizer/prod/mcp", "**/prod"); v.Public || !v.Project || len(v.Callers) != 2 {
		t.Errorf("%+v", v)
	}
	for _, bad := range [][]string{{"privat"}, {"Public"}, {"text-tools"}, {""}, {"public", "project"}, {"private", "a/*"}, {"a/pr*"}} {
		if v, err := ParseVisibility(bad); err == nil {
			t.Errorf("%q was read as %+v", bad, v)
		}
	}
}

func TestVisibilityIsWrittenAsItIsRead(t *testing.T) {
	for _, items := range [][]string{{"public"}, {"private"}, {"project"}, {"project", "a/prod/f", "*/prod/*"}, {"*/*/*"}} {
		if got := visibility(t, items...).Strings(); strings.Join(got, " ") != strings.Join(items, " ") {
			t.Errorf("%v became %v", items, got)
		}
	}
}

func TestScopes(t *testing.T) {
	own := pattern(t, "me/prod")
	g, err := ParseScope("cactus.v1.function.list", own)
	if err != nil || g.On != own || !g.Actions[FunctionList] || len(g.Actions) != 1 {
		t.Errorf("%+v %v", g, err)
	}
	g, err = ParseScope("cactus.role.viewer@shop", own)
	if err != nil || g.On != InProject("shop") || !g.Actions[VariableList] || g.Actions[VariableSet] {
		t.Errorf("%+v %v", g, err)
	}
	for _, bad := range []string{
		"", "cactus.v1.*", "cactus.v1.project.*", "cactus.v1.project.destroy", "project.list", "cactus.role.admin",
		"cactus.v1.platform.admin", "cactus.v1.project.get@", "cactus.v1.project.get@a/pr*", "deploy",
	} {
		if g, err := ParseScope(bad, own); err == nil {
			t.Errorf("%q was read as %+v", bad, g)
		}
	}
}

func TestRolesGrow(t *testing.T) {
	viewer, _ := Role("viewer")
	deployer, _ := Role("deployer")
	owner, _ := Role("owner")
	for a := range viewer {
		if !deployer[a] || a.Changes() {
			t.Errorf("viewer has %s", a)
		}
	}
	for a := range deployer {
		if !owner[a] {
			t.Errorf("deployer has %s and owner does not", a)
		}
	}
	for _, a := range []Action{ProjectCreate, PlatformAdmin} {
		if owner[a] {
			t.Errorf("owning a project must not give %s", a)
		}
	}
	if deployer[ProjectDelete] || deployer[EnvironmentRetire] {
		t.Error("a deployer deletes nothing but variables")
	}
	viewer[ProjectDelete] = true
	if again, _ := Role("viewer"); again[ProjectDelete] {
		t.Error("a caller changed a built-in role")
	}
}

// fn is the function me/prod/f with scopes, and the limit "everything".
func fn(t *testing.T, scopes ...string) *Function {
	return &Function{
		ID:     at("me/prod/f"),
		Scopes: grants(t, "me/prod", scopes...),
		Limit:  []Grant{{Actions: Everything(), On: Anywhere}},
	}
}

func person(t *testing.T, scopes ...string) *Person {
	return &Person{Name: "ada", Grants: grants(t, "*", scopes...)}
}

func TestAllow(t *testing.T) {
	limited := fn(t, "cactus.role.owner@*")
	limited.Limit = DefaultLimit("me")
	readOnly := fn(t, "cactus.role.owner@*")
	readOnly.Limit = grants(t, "*", "cactus.role.viewer@*")
	preview := fn(t, "cactus.role.owner@*")
	preview.Unreviewed = true
	admin := &Person{Name: "root", Grants: []Grant{{Actions: Everything(), On: Anywhere}}}

	cases := []struct {
		name string
		who  Subject
		do   Action
		on   string
		want bool
	}{
		{"nobody", Subject{}, ProjectGet, "shop", false},
		{"viewer reads", Subject{Person: person(t, "cactus.role.viewer@shop")}, ProjectGet, "shop", true},
		{"viewer reads elsewhere", Subject{Person: person(t, "cactus.role.viewer@shop")}, ProjectGet, "bank", false},
		{"viewer deletes", Subject{Person: person(t, "cactus.role.viewer@shop")}, ProjectDelete, "shop", false},
		{"rights add up", Subject{Person: person(t, "cactus.role.viewer@shop", "cactus.role.owner@shop")}, ProjectDelete, "shop", true},
		{"deployer of dev finds the project", Subject{Person: person(t, "cactus.role.deployer@shop/dev")}, ProjectGet, "shop", true},
		{"deployer of dev deploys the project", Subject{Person: person(t, "cactus.role.deployer@shop/dev")}, ProjectDeploy, "shop", false},
		{"deployer of dev sets there", Subject{Person: person(t, "cactus.role.deployer@shop/dev")}, VariableSet, "shop/dev", true},
		{"deployer of dev sets in prod", Subject{Person: person(t, "cactus.role.deployer@shop/dev")}, VariableSet, "shop/prod", false},
		{"owner of a project creates another", Subject{Person: person(t, "cactus.role.owner@shop")}, ProjectCreate, "", false},
		{"granted everywhere creates", Subject{Person: person(t, "cactus.v1.project.create@*")}, ProjectCreate, "", true},
		{"owner of a project lists every project", Subject{Person: person(t, "cactus.role.owner@shop")}, ProjectList, "", false},
		{"admin administers", Subject{Person: admin}, PlatformAdmin, "", true},

		{"function without scopes", Subject{Function: fn(t)}, ProjectGet, "me", false},
		{"function reads its own project", Subject{Function: fn(t, "cactus.v1.project.get")}, ProjectGet, "me", true},
		{"own scope elsewhere", Subject{Function: fn(t, "cactus.v1.project.get")}, ProjectGet, "shop", false},
		{"function alone changes", Subject{Function: fn(t, "cactus.role.owner@*")}, VariableSet, "me/prod", false},
		{"scope beyond the limit", Subject{Function: limited}, ProjectGet, "shop", false},
		{"scope within the limit", Subject{Function: limited}, ProjectGet, "me", true},
		{"preview", Subject{Function: preview}, ProjectGet, "me", false},

		{"for an owner", Subject{person(t, "cactus.role.owner@shop"), fn(t, "cactus.role.owner@*")}, ProjectDelete, "shop", true},
		{"for a viewer", Subject{person(t, "cactus.role.viewer@shop"), fn(t, "cactus.role.owner@*")}, ProjectDelete, "shop", false},
		{"for an owner, limited", Subject{person(t, "cactus.role.owner@shop"), readOnly}, ProjectDelete, "shop", false},
		{"for an owner, scopes read only", Subject{person(t, "cactus.role.owner@shop"), fn(t, "cactus.role.viewer@*")}, ProjectDelete, "shop", false},
		{"for an admin, administering", Subject{admin, fn(t, "cactus.role.owner@*")}, PlatformAdmin, "", false},
		{"preview for an owner", Subject{person(t, "cactus.role.owner@me"), preview}, ProjectGet, "me", false},
	}
	for _, c := range cases {
		d := Allow(c.who, c.do, at(c.on))
		if d.Allowed != c.want || d.Reason == "" {
			t.Errorf("%s: %+v, want %v", c.name, d, c.want)
		}
		if d.Allowed && !Holds(c.who, c.do) {
			t.Errorf("%s: allowed, but Holds denies it", c.name)
		}
	}
}

func TestInvoke(t *testing.T) {
	invoke := "cactus.v1.function.invoke"
	near := &Function{ID: at("shop/prod/web")}
	dev := &Function{ID: at("shop/dev/web")}
	preview := &Function{ID: at("shop/ada~shop~1/web"), Unreviewed: true}
	scoped := fn(t, invoke+"@shop/prod/count")
	outside := fn(t, invoke+"@shop/prod/count")
	outside.Limit = DefaultLimit("me")
	forbidden := fn(t, invoke+"@shop/prod/count")
	forbidden.Limit = nil

	cases := []struct {
		name string
		who  Subject
		v    []string
		want bool
	}{
		{"public, nobody", Subject{}, []string{"public"}, true},
		{"private, nobody", Subject{}, []string{"private"}, false},
		{"everyone's functions, nobody", Subject{}, []string{"**"}, false},
		{"private, with the right", Subject{Person: person(t, invoke+"@shop")}, []string{"private"}, true},
		{"private, without the right", Subject{Person: person(t, "cactus.role.viewer@shop")}, []string{"private"}, false},
		{"private, right on another function", Subject{Person: person(t, invoke+"@shop/prod/other")}, []string{"private"}, false},

		{"project, same project", Subject{Function: near}, []string{"project"}, true},
		{"project, other environment", Subject{Function: dev}, []string{"project"}, false},
		{"project, other project", Subject{Function: scoped}, []string{"project"}, false},
		{"private, same project", Subject{Function: near}, []string{"private"}, false},
		{"listed in the same project needs no scope", Subject{Function: dev}, []string{"shop/dev"}, true},

		{"both sides agree", Subject{Function: scoped}, []string{"me/prod/f"}, true},
		{"the default limit lets calls out", Subject{Function: outside}, []string{"me/*"}, true},
		{"only the target agrees", Subject{Function: fn(t)}, []string{"me/prod/f"}, false},
		{"only the caller agrees", Subject{Function: scoped}, []string{"other/*"}, false},
		{"an admin forbids it", Subject{Function: forbidden}, []string{"me/prod/f"}, false},
		{"project and a pattern", Subject{Function: scoped}, []string{"project", "**/prod"}, true},

		{"patterns skip previews", Subject{Function: preview}, []string{"**"}, false},
		{"patterns skip previews of the project", Subject{Function: preview}, []string{"shop/*"}, false},

		{"for a person with the right", Subject{person(t, invoke+"@shop"), scoped}, []string{"me/*"}, true},
		{"for a person without it", Subject{person(t, "cactus.role.viewer@shop"), scoped}, []string{"me/*"}, false},
		{"a person's right does not open the target", Subject{person(t, invoke+"@shop"), scoped}, []string{"private"}, false},
	}
	for _, c := range cases {
		d := Invoke(c.who, at("shop/prod/count"), visibility(t, c.v...))
		if d.Allowed != c.want || d.Reason == "" {
			t.Errorf("%s: %+v, want %v", c.name, d, c.want)
		}
	}
	if d := Invoke(Subject{Function: near}, at("shop/prod/count"), Visibility{}); d.Allowed {
		t.Error("a visibility nobody loaded must be private")
	}
}

func TestWider(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"public", "private", true}, {"public", "project", true}, {"project", "private", true}, {"shop/*", "private", true}, {"shop/*", "project", true},
		{"private", "public", false}, {"private", "private", false}, {"project", "project", false}, {"shop/*", "shop/*", false}, {"public", "public", false},
	} {
		a, _ := ParseVisibility([]string{tc.a})
		b, _ := ParseVisibility([]string{tc.b})
		if a.Wider(b) != tc.want {
			t.Errorf("%s wider than %s: %v", tc.a, tc.b, !tc.want)
		}
	}
}
