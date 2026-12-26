// Package projectconfig parses, validates and merges cactus.yaml.
package projectconfig

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// Config is the parsed cactus.yaml.
type Config struct {
	Version      int                    `yaml:"version"`
	Project      string                 `yaml:"project"`
	Runtime      string                 `yaml:"runtime"`
	Source       Source                 `yaml:"source"`
	Routing      Routing                `yaml:"routing"`
	Environments map[string]Environment `yaml:"environments"`
	// Stages are environments in the order that a release goes through them.
	Stages     []string                  `yaml:"stages"`
	Previews   Previews                  `yaml:"previews"`
	Versions   Versions                  `yaml:"versions"`
	Defaults   FunctionConfig            `yaml:"defaults"`
	Connectors map[string]Connector      `yaml:"env_connectors"`
	Env        map[string]EnvVars        `yaml:"env"`
	Functions  map[string]FunctionConfig `yaml:"functions"`
	// Settings are numbers of the platform that the project asks to change, such
	// as call.timeout. The pipeline checks them.
	Settings map[string]Setting `yaml:"settings"`

	written FunctionConfig // Defaults without the values Cactus fills in
}

// Setting is a value as it is written, and where.
type Setting struct {
	Value string
	Line  int
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (s *Setting) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: a setting is one value, such as call.timeout: 2m", n.Line)
	}
	s.Value, s.Line = n.Value, n.Line
	return nil
}

type Source struct {
	Root    string   `yaml:"root"`
	Include []string `yaml:"include"`
}

// Routing modes.
const (
	RoutePath      = "path"
	RouteSubdomain = "subdomain"
	RouteBoth      = "both"
)

type Routing struct {
	Mode       string `yaml:"mode"`
	BaseDomain string `yaml:"base_domain"`
}

type Environment struct {
	Branch string `yaml:"branch"`
	Domain string `yaml:"domain"`
	Debug  bool   `yaml:"debug"`
	// Restricted environments serve real users: debug calls are refused there.
	Restricted bool     `yaml:"restricted"`
	Entries    string   `yaml:"entries"`
	Optimize   string   `yaml:"optimize"`
	Routing    *Routing `yaml:"routing"`
}

type Previews struct {
	Enabled bool     `yaml:"enabled"`
	TTL     string   `yaml:"ttl"`
	Entries []string `yaml:"entries"`
	EnvFrom string   `yaml:"env_from"`
}

type Versions struct {
	Tags string `yaml:"tags"`
}

// FunctionConfig holds the settings that can be set globally, per controller
// or per function. Zero values mean "not set" so layers can be merged.
type FunctionConfig struct {
	Isolation string    `yaml:"isolation"`
	Network   string    `yaml:"network"`
	Optimize  string    `yaml:"optimize"`
	Warm      *int      `yaml:"warm"`
	Resources Resources `yaml:"resources"`
	// Cache and Vary are those of lookup.Spec. "0s" turns the cache off.
	Cache       string   `yaml:"cache" json:",omitempty"`
	Vary        Strings  `yaml:"vary" json:",omitempty"`
	Middlewares []string `yaml:"middlewares"`
	Exits       Exits    `yaml:"exits"`

	// Precedence says whether the settings next to it replace those of the code
	// (PrecedenceOverride) or only fill in what it leaves out (the default).
	Precedence string `yaml:"precedence" json:",omitempty"`
	// Visibility, Scopes and Attributes are nil when the file does not set them.
	// The pipeline checks them, together with those of the code.
	Visibility Strings        `yaml:"visibility" json:"-"`
	Scopes     Strings        `yaml:"scopes" json:"-"`
	Attributes map[string]any `yaml:"attributes" json:"-"`
}

// Values of FunctionConfig.Precedence.
const (
	PrecedenceDefault  = "default"
	PrecedenceOverride = "override"
)

// Strings is a list that can be written as a single string.
type Strings []string

// UnmarshalYAML implements yaml.Unmarshaler.
func (s *Strings) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		var one string
		if err := n.Decode(&one); err != nil {
			return err
		}
		*s = Strings{one}
		return nil
	}
	list := []string{}
	if err := n.Decode(&list); err != nil {
		return err
	}
	*s = list
	return nil
}

type Resources struct {
	CPU            string `yaml:"cpu"`
	Memory         string `yaml:"memory"`
	Timeout        string `yaml:"timeout"`
	MaxConcurrency int    `yaml:"max_concurrency"`
}

type Exits struct {
	OnError []map[string]string `yaml:"on_error"`
}

type Connector struct {
	Type    string `yaml:"type"`
	Address string `yaml:"address"`
	Auth    string `yaml:"auth"`
	Role    string `yaml:"role"`
	Mount   string `yaml:"mount"`
}

// EnvVars maps variable names to their value or reference.
type EnvVars map[string]EnvValue

// EnvValue is either a literal or a reference to a connector. Values of
// secrets are never stored in the config, only references.
type EnvValue struct {
	Literal string
	From    string `yaml:"from"`
	Path    string `yaml:"path"`
	Key     string `yaml:"key"`
	Name    string `yaml:"name"`
	Secret  bool   `yaml:"secret"`
}

// IsRef reports whether the value is resolved through a connector.
func (v EnvValue) IsRef() bool { return v.Literal == "" }

// UnmarshalYAML accepts a scalar literal or a reference mapping.
func (v *EnvValue) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		v.Literal = n.Value
		return nil
	}
	type plain EnvValue
	var p plain
	if err := n.Decode(&p); err != nil {
		return err
	}
	*v = EnvValue(p)
	return nil
}
