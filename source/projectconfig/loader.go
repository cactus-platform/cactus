package projectconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"

	"gopkg.in/yaml.v3"
)

// FileNames are the accepted config file names, in priority order.
var FileNames = []string{"cactus.yaml", "cactus.yml", ".cactuscfg"}

// ErrNoConfig is returned by Find when no config file exists.
var ErrNoConfig = errors.New("projectconfig: no cactus.yaml found")

// Find locates the config file under root.
func Find(fsys fs.FS, root string) (string, error) {
	for _, n := range FileNames {
		p := path.Join(root, n)
		if st, err := fs.Stat(fsys, p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", ErrNoConfig
}

// Parse decodes a config document. Unknown keys are errors, so typos surface.
func Parse(data []byte) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("projectconfig: %w", err)
	}
	c.applyDefaults()
	return &c, nil
}

// Load finds, parses and validates the config under root. A missing file
// yields the default config, so projects can start without one.
func Load(fsys fs.FS, root string) (*Config, []Diagnostic, error) {
	p, err := Find(fsys, root)
	if errors.Is(err, ErrNoConfig) {
		c, _ := Parse(nil)
		return c, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	data, err := fs.ReadFile(fsys, p)
	if err != nil {
		return nil, nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, []Diagnostic{{Severity: "error", Code: "CFG100", Message: err.Error(), File: p}}, nil
	}
	return c, c.Validate(p), nil
}

func (c *Config) applyDefaults() {
	c.written = c.Defaults
	if c.Version == 0 {
		c.Version = 1
	}
	if c.Routing.Mode == "" {
		c.Routing.Mode = RoutePath
	}
	if c.Source.Root == "" {
		c.Source.Root = "."
	}
	if c.Previews.TTL == "" {
		c.Previews.TTL = "72h"
	}
	if c.Defaults.Isolation == "" {
		c.Defaults.Isolation = "pod"
	}
	if c.Defaults.Network == "" {
		c.Defaults.Network = "isolated"
	}
	if c.Defaults.Optimize == "" {
		c.Defaults.Optimize = "suggest"
	}
}
