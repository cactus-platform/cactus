package projectconfig

// Merge returns base overridden by over: every field set in over wins.
// It implements one step of the precedence chain; callers apply it from the
// lowest layer (platform defaults) to the highest.
func Merge(base, over FunctionConfig) FunctionConfig {
	out := base
	if over.Isolation != "" {
		out.Isolation = over.Isolation
	}
	if over.Network != "" {
		out.Network = over.Network
	}
	if over.Optimize != "" {
		out.Optimize = over.Optimize
	}
	if over.Warm != nil {
		w := *over.Warm
		out.Warm = &w
	}
	if over.Resources.CPU != "" {
		out.Resources.CPU = over.Resources.CPU
	}
	if over.Resources.Memory != "" {
		out.Resources.Memory = over.Resources.Memory
	}
	if over.Resources.Timeout != "" {
		out.Resources.Timeout = over.Resources.Timeout
	}
	if over.Resources.MaxConcurrency != 0 {
		out.Resources.MaxConcurrency = over.Resources.MaxConcurrency
	}
	if over.Cache != "" {
		out.Cache = over.Cache
	}
	if over.Vary != nil {
		out.Vary = over.Vary
	}
	if len(over.Middlewares) > 0 {
		out.Middlewares = append(append([]string(nil), base.Middlewares...), over.Middlewares...)
	}
	if over.Precedence != "" {
		out.Precedence = over.Precedence
	}
	if len(over.Exits.OnError) > 0 {
		out.Exits.OnError = over.Exits.OnError
	}
	return out
}

// ForFunction returns the settings from the config for the named function
// (defaults, then functions.<name>). Code-side and policy layers are applied
// by the caller on top and clamp it, respectively.
func (c *Config) ForFunction(name string) FunctionConfig {
	return Merge(c.Defaults, c.Functions[name])
}

// EnvironmentForBranch returns the environment a branch deploys to.
func (c *Config) EnvironmentForBranch(branch string) (string, bool) {
	for _, name := range sortedKeys(c.Environments) {
		if c.Environments[name].Branch == branch {
			return name, true
		}
	}
	return "", false
}

// Layer is one place that can set a function up.
type Layer struct {
	Where string // "functions.count", "defaults", or "" for Cactus's own values
	// Override is set when the layer wins over the code.
	Override bool
	FunctionConfig
}

// Layers returns where the settings of a function come from, strongest first.
// The ones that override come before the code, the others after it.
func (c *Config) Layers(name string) []Layer {
	builtin := c.Defaults
	if c.written.Isolation != "" {
		builtin.Isolation = ""
	}
	if c.written.Network != "" {
		builtin.Network = ""
	}
	if c.written.Optimize != "" {
		builtin.Optimize = ""
	}
	own := c.Functions[name]
	return []Layer{
		{"functions." + name, own.Precedence == PrecedenceOverride, own},
		{"defaults", c.written.Precedence == PrecedenceOverride, c.written},
		{"", false, FunctionConfig{Isolation: builtin.Isolation, Network: builtin.Network, Optimize: builtin.Optimize}},
	}
}

// SettingValues returns the settings without their lines.
func (c *Config) SettingValues() map[string]string {
	out := map[string]string{}
	for k, s := range c.Settings {
		out[k] = s.Value
	}
	return out
}
