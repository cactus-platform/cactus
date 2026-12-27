package lookup

import (
	"fmt"
	"slices"
)

// Inherit gives the options of a class to its methods, whatever the language. What a
// method says itself wins. Two options add up instead: the middlewares of the class
// run first, and attributes are merged key by key.
func (c *Controller) Inherit() []Diagnostic {
	if c.Name == "" {
		return nil
	}
	var out []Diagnostic
	d := c.Defaults
	shared, err := NormalizeAttributes(d.Attributes)
	if err != nil {
		return []Diagnostic{{Severity: SeverityError, Code: CodeAttributes, File: d.File, Line: d.Line, Message: fmt.Sprintf("%s: %v", c.Name, err)}}
	}
	for i := range c.Children {
		s := &c.Children[i]
		s.Controller, s.Prefix = c.Name, d.Prefix
		or(&s.Isolation, d.Isolation)
		or(&s.Network, d.Network)
		or(&s.Optimize, d.Optimize)
		inherit := func(option string, missing, given bool) bool {
			if missing && given {
				s.Inherited = append(s.Inherited, option)
			}
			return missing && given
		}
		if inherit(OptionAuth, s.Auth == "", d.Auth != "") {
			s.Auth = d.Auth
		}
		if inherit(OptionRetries, s.Retries == nil, d.Retries != nil) {
			s.Retries = d.Retries
		}
		if inherit(OptionOnSuccess, s.OnSuccess == nil, d.OnSuccess != nil) {
			s.OnSuccess = slices.Clone(d.OnSuccess)
		}
		if inherit(OptionOnError, s.OnError == nil, d.OnError != nil) {
			s.OnError = slices.Clone(d.OnError)
		}
		or(&s.Resources.CPU, d.Resources.CPU)
		or(&s.Resources.Memory, d.Resources.Memory)
		or(&s.Resources.Timeout, d.Resources.Timeout)
		or(&s.Resources.MaxConcurrency, d.Resources.MaxConcurrency)
		if s.Resources.Pin == nil {
			s.Resources.Pin = d.Resources.Pin
		}
		if !s.WarmDeclared {
			s.Warm, s.WarmDeclared = d.Warm, d.WarmDeclared
		}
		if s.Visibility == nil {
			s.Visibility = slices.Clone(d.Visibility) // each is resolved on its own later
		}
		if s.Scopes == nil {
			s.Scopes = slices.Clone(d.Scopes)
		}
		s.Middlewares = append(slices.Clone(d.Middlewares), s.Middlewares...)
		s.MiddlewareGroups = append(slices.Clone(d.MiddlewareGroups), s.MiddlewareGroups...)
		if shared == nil {
			continue
		}
		own, err := NormalizeAttributes(s.Attributes)
		if err != nil {
			out = append(out, Diagnostic{Severity: SeverityError, Code: CodeAttributes, File: s.File, Line: s.Line, Message: fmt.Sprintf("%s: %v", s.Name, err)})
			continue
		}
		s.Attributes = MergeAttributes(shared, own)
	}
	return out
}

// CodeAttributes is the code of attributes that contradict each other, in code or in
// cactus.yaml.
const CodeAttributes = "CFG133"

// Options that Spec.Inherited can name.
const (
	OptionAuth      = "auth"
	OptionRetries   = "retries"
	OptionOnSuccess = "on_success"
	OptionOnError   = "on_error"
)

func or[T comparable](v *T, fallback T) {
	var zero T
	if *v == zero {
		*v = fallback
	}
}
