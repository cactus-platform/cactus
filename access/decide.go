package access

import (
	"fmt"
	"slices"
	"strings"
)

// Grant allows actions on what a pattern matches.
type Grant struct {
	Actions Actions
	On      Pattern
	// From says where it comes from, for explanations: "group backend".
	From string
}

// ParseScope reads action@pattern or role@pattern. Without a pattern the scope
// is about own, the Function's project and environment.
func ParseScope(s string, own Pattern) (Grant, error) {
	name, on, found := strings.Cut(s, "@")
	actions, err := actionsOf(name)
	if err != nil {
		return Grant{}, err
	}
	g := Grant{Actions: actions, On: own, From: s}
	if found {
		if g.On, err = ParsePattern(on); err != nil {
			return Grant{}, err
		}
	}
	return g, nil
}

// ResolveScope checks a scope and replaces the name of its project by its id.
func ResolveScope(s string, id func(name string) (string, error)) (string, error) {
	action, on, found := strings.Cut(s, "@")
	if _, err := actionsOf(action); err != nil {
		return "", err
	}
	if !found {
		return s, nil // about the project it belongs to
	}
	p, err := ParsePattern(on)
	if err != nil {
		return "", err
	}
	if p, err = p.Resolve(id); err != nil {
		return "", err
	}
	return action + "@" + p.String(), nil
}

// Beyond returns the actions of a scope that a limit does not allow on all of
// what the scope is about.
func Beyond(scope Grant, limit []Grant) []Action {
	var out []Action
	for a := range scope.Actions {
		if !slices.ContainsFunc(limit, func(l Grant) bool { return l.Actions[a] && l.On.contains(scope.On) }) {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return out
}

// DefaultLimit is the limit of a project for which an admin set none: itself,
// and calls to other projects, since the target has to agree to those anyway.
func DefaultLimit(project string) []Grant {
	return []Grant{
		{Actions: NewActions(scopable...), On: InProject(project), From: "default limit"},
		{Actions: NewActions(FunctionInvoke), On: Anywhere, From: "default limit"},
	}
}

// Person is a user, or the holder of an API token.
type Person struct {
	Name   string
	Grants []Grant
}

// Function is a Function that calls another one or the platform.
type Function struct {
	ID Resource
	// Unreviewed is set for previews and tags: their scopes are ignored and no
	// pattern matches them.
	Unreviewed bool
	Scopes     []Grant
	Limit      []Grant
}

// Subject is who asks. With both, the Function acts for the Person and needs
// the rights of the two. With neither, nobody Cactus knows is asking.
type Subject struct {
	Person   *Person
	Function *Function
}

func (s Subject) String() string {
	switch {
	case s.Function != nil && s.Person != nil:
		return s.Function.ID.String() + " for " + s.Person.Name
	case s.Function != nil:
		return s.Function.ID.String()
	case s.Person != nil:
		return s.Person.Name
	}
	return "an unknown caller"
}

// Decision is an answer. The reason is for logs and administrators: it can name
// things the caller may not know about.
type Decision struct {
	Allowed bool
	Reason  string
}

func yes(format string, args ...interface{}) Decision {
	return Decision{true, fmt.Sprintf(format, args...)}
}

func no(format string, args ...interface{}) Decision {
	return Decision{false, fmt.Sprintf(format, args...)}
}

func find(grants []Grant, a Action, on Resource) (Grant, bool) {
	for _, g := range grants {
		if g.Actions[a] && (g.On.Covers(on) || partial[a] && on.Project != "" && g.On.Touches(on)) {
			return g, true
		}
	}
	return Grant{}, false
}

// Allow decides an action on the platform API.
func Allow(s Subject, a Action, on Resource) Decision {
	if s.Function == nil && s.Person == nil {
		return no("nobody is authenticated")
	}
	if s.Function != nil {
		if d := s.Function.may(a, on); !d.Allowed {
			return d
		}
		if s.Person == nil {
			if a.Changes() {
				return no("%s may do %s only for a person", s.Function.ID, a)
			}
			return yes("%s has it in its scopes", s.Function.ID)
		}
	}
	return s.Person.may(a, on)
}

// Holds reports whether s could be allowed a on some resource.
func Holds(s Subject, a Action) bool {
	has := func(grants []Grant) bool {
		for _, g := range grants {
			if g.Actions[a] {
				return true
			}
		}
		return false
	}
	if s.Function == nil && s.Person == nil {
		return false
	}
	if f := s.Function; f != nil {
		if f.Unreviewed || !has(f.Scopes) || !has(f.Limit) || (s.Person == nil && a.Changes()) {
			return false
		}
	}
	return s.Person == nil || has(s.Person.Grants)
}

func (f *Function) may(a Action, on Resource) Decision {
	if a == PlatformAdmin {
		return no("no function may administer the platform")
	}
	if f.Unreviewed {
		return no("%s is a preview or a tag, which have no scopes", f.ID)
	}
	if _, ok := find(f.Scopes, a, on); !ok {
		return no("%s has no scope for %s on %s", f.ID, a, on)
	}
	if _, ok := find(f.Limit, a, on); !ok {
		return no("the limit of project %s excludes %s on %s", f.ID.Project, a, on)
	}
	return yes("in the scopes and the limit of %s", f.ID)
}

func (p *Person) may(a Action, on Resource) Decision {
	g, ok := find(p.Grants, a, on)
	if !ok {
		return no("%s has no right to %s on %s", p.Name, a, on)
	}
	return yes("%s has the right (%s)", p.Name, g.From)
}

// Invoke decides a call to a Function.
func Invoke(s Subject, target Resource, v Visibility) Decision {
	if v.Public {
		return yes("%s is public", target)
	}
	if f := s.Function; f != nil {
		if d := f.reaches(target, v); !d.Allowed {
			return d
		}
		if s.Person == nil {
			return yes("%s accepts %s", target, f.ID)
		}
	}
	if s.Person == nil {
		return no("%s is not public and nobody is authenticated", target)
	}
	return s.Person.may(FunctionInvoke, target)
}

func (f *Function) reaches(target Resource, v Visibility) Decision {
	same := f.ID.Project == target.Project
	if v.Project && same && f.ID.Environment == target.Environment {
		return yes("same project and environment")
	}
	listed := false
	for _, p := range v.Callers {
		listed = listed || !f.Unreviewed && p.Covers(f.ID)
	}
	if !listed {
		return no("the visibility of %s does not include %s", target, f.ID)
	}
	if same {
		return yes("listed in the visibility of %s", target)
	}
	return f.may(FunctionInvoke, target)
}
