package access

import (
	"fmt"
	"strings"
)

// Resource is what an action is done on. Project is a project's permanent id,
// so that a new project with an old name inherits nothing. Empty parts mean the
// whole: no Function is a whole environment, nothing at all is the platform.
type Resource struct {
	Project     string
	Environment string
	Function    string
}

func (r Resource) String() string {
	if r == (Resource{}) {
		return "the platform"
	}
	out := r.Project
	for _, p := range []string{r.Environment, r.Function} {
		if p == "" {
			break
		}
		out += "/" + p
	}
	return out
}

const wildcard = "*"

// Pattern matches Functions by project, environment and name. Each part is an
// exact value or "*".
type Pattern struct {
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Function    string `json:"function"`
}

// Anywhere matches everything.
var Anywhere = Pattern{wildcard, wildcard, wildcard}

// InProject matches everything in a project.
func InProject(id string) Pattern { return Pattern{id, wildcard, wildcard} }

func (p Pattern) String() string {
	return p.Project + "/" + p.Environment + "/" + p.Function
}

// ParsePattern reads a pattern such as text-tools/prod/count, text-tools/*,
// **/prod or *. Parts left out at the end match anything, and a leading "**"
// stands for the project, so **/prod is about environments, never about a
// Function called prod.
func ParsePattern(s string) (Pattern, error) {
	parts := strings.Split(s, "/")
	if len(parts) > 3 {
		return Pattern{}, fmt.Errorf("pattern %q has more than project/environment/function", s)
	}
	out := [3]string{wildcard, wildcard, wildcard}
	for i, part := range parts {
		switch {
		case part == "":
			return Pattern{}, fmt.Errorf("pattern %q has an empty part", s)
		case part == "**" && i != 0 && i != len(parts)-1:
			return Pattern{}, fmt.Errorf("pattern %q: ** can only be first or last", s)
		case part == "**":
			part = wildcard
		case part != wildcard && strings.Contains(part, "*"):
			return Pattern{}, fmt.Errorf("pattern %q: * replaces a whole part, not a piece of %q", s, part)
		}
		out[i] = part
	}
	return Pattern{out[0], out[1], out[2]}, nil
}

// Resolve replaces the project's name with its id.
func (p Pattern) Resolve(id func(name string) (string, error)) (Pattern, error) {
	if p.Project == wildcard {
		return p, nil
	}
	project, err := id(p.Project)
	if err != nil {
		return Pattern{}, err
	}
	p.Project = project
	return p, nil
}

// Covers reports whether all of r is matched.
func (p Pattern) Covers(r Resource) bool {
	return covers(p.Project, r.Project) && covers(p.Environment, r.Environment) && covers(p.Function, r.Function)
}

// contains reports whether p matches everything that q matches.
func (p Pattern) contains(q Pattern) bool {
	in := func(p, q string) bool { return p == wildcard || p == q }
	return in(p.Project, q.Project) && in(p.Environment, q.Environment) && in(p.Function, q.Function)
}

func covers(pattern, part string) bool { return pattern == wildcard || (part != "" && pattern == part) }

// Touches reports whether a part of r is matched.
func (p Pattern) Touches(r Resource) bool {
	return touches(p.Project, r.Project) && touches(p.Environment, r.Environment) && touches(p.Function, r.Function)
}

func touches(pattern, part string) bool { return pattern == wildcard || part == "" || pattern == part }
