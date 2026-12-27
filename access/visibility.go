package access

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Words of a visibility.
const (
	Public  = "public"
	Project = "project"
	Private = "private"
)

// Visibility is who may call a Function. The zero value is private: a caller
// that forgets to load it opens nothing.
type Visibility struct {
	Public  bool      // anyone, Cactus does not even ask who
	Project bool      // Functions of the same project and environment
	Callers []Pattern // other Functions
}

// ParseVisibility reads the words and patterns of a visibility. Nothing at all
// means public, the default. A pattern has a "/" or a "*", so that a misspelled
// word is an error and not the name of a project.
func ParseVisibility(items []string) (Visibility, error) {
	if len(items) == 0 {
		return Visibility{Public: true}, nil
	}
	var v Visibility
	private := false
	for _, item := range items {
		switch {
		case item == Public:
			v.Public = true
		case item == Project:
			v.Project = true
		case item == Private:
			private = true
		case strings.ContainsAny(item, "/*"):
			p, err := ParsePattern(item)
			if err != nil {
				return Visibility{}, err
			}
			v.Callers = append(v.Callers, p)
		default:
			return Visibility{}, fmt.Errorf("unknown visibility %q: use public, project, private, or a pattern such as %s/*", item, item)
		}
	}
	if (v.Public || private) && len(items) > 1 {
		return Visibility{}, errors.New("public and private cannot be combined with anything else")
	}
	return v, nil
}

// Strings is what ParseVisibility reads back as v.
func (v Visibility) Strings() []string {
	var out []string
	switch {
	case v.Public:
		return []string{Public}
	case v.Project:
		out = append(out, Project)
	case len(v.Callers) == 0:
		return []string{Private}
	}
	for _, p := range v.Callers {
		out = append(out, p.String())
	}
	return out
}

// Resolve replaces the names of projects with their ids.
func (v Visibility) Resolve(id func(name string) (string, error)) (Visibility, error) {
	callers := make([]Pattern, 0, len(v.Callers))
	for _, p := range v.Callers {
		r, err := p.Resolve(id)
		if err != nil {
			return Visibility{}, err
		}
		callers = append(callers, r)
	}
	v.Callers = callers
	return v, nil
}

// Wider reports whether v lets someone in that other keeps out.
func (v Visibility) Wider(other Visibility) bool {
	switch {
	case other.Public:
		return false
	case v.Public, v.Project && !other.Project:
		return true
	}
	return slices.ContainsFunc(v.Callers, func(p Pattern) bool { return !slices.Contains(other.Callers, p) })
}
