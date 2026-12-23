package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/source/projectconfig"
)

const configFile = "cactus.yaml"

// configure completes the specs with the settings of cactus.yaml ("defaults",
// then "functions.<name>"). What the code declares wins.
func configure(cfg *projectconfig.Config, specs []lookup.Spec) []lookup.Diagnostic {
	var diags []lookup.Diagnostic
	report := func(severity lookup.Severity, code, format string, args ...any) {
		diags = append(diags, lookup.Diagnostic{Severity: severity, Code: code, File: configFile, Message: fmt.Sprintf(format, args...)})
	}
	known := map[string]bool{}
	for i := range specs {
		s := &specs[i]
		known[s.Name] = true
		c := cfg.ForFunction(s.Name)
		if len(c.Middlewares) > 0 {
			// Skipping them silently would deploy a function without its checks.
			report(lookup.SeverityError, "CFG130", "middlewares of %s: middlewares can only be declared in code", s.Name)
		}
		if s.Warm == 0 && c.Warm != nil {
			s.Warm = *c.Warm
		}
		inherit(&s.Network, c.Network)
		inherit(&s.Isolation, c.Isolation)
		inherit(&s.Optimize, c.Optimize)
		inherit(&s.Resources.CPU, c.Resources.CPU)
		inherit(&s.Resources.Memory, c.Resources.Memory)
		inherit(&s.Resources.Timeout, c.Resources.Timeout)
		if s.Resources.MaxConcurrency == 0 {
			s.Resources.MaxConcurrency = c.Resources.MaxConcurrency
		}
	}
	var unknown []string
	for name := range cfg.Functions {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	slices.Sort(unknown)
	for _, name := range unknown {
		report(lookup.SeverityWarning, "CFG131", "functions.%s: the project has no function of that name", name)
	}
	return diags
}

func inherit(value *string, fallback string) {
	if *value == "" {
		*value = fallback
	}
}

// versionHash identifies a function version. A release reuses the version with
// the same hash, settings included, and cactus.yaml may lie outside the source
// root, so its settings have to be part of it. The image is reused either way.
func versionHash(content string, c projectconfig.FunctionConfig) string {
	if reflect.ValueOf(c).IsZero() {
		return content
	}
	b, err := json.Marshal(c)
	if err != nil { // plain strings and numbers
		panic(err)
	}
	h := sha256.New()
	h.Write([]byte(content))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}
