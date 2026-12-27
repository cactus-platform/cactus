// Package lookup finds cactuized functions in a source tree (FunctionLookup).
// Language analyzers emit the language-neutral Spec defined here.
package lookup

import (
	"encoding/json"

	"github.com/cactus-platform/cactus/id/crn"
)

// Param is one argument of a function.
type Param struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // string, number, bool, object, array
	Required bool   `json:"required"`
}

// Binding is a trigger or a destination, e.g. http POST /orders or queue alerts.
type Binding struct {
	Kind   string            `json:"kind"` // a kind of build/trigger
	Params map[string]string `json:"params,omitempty"`
}

// Resources are the requested execution limits. Zero values mean "inherit".
type Resources struct {
	CPU            string   `json:"cpu,omitempty"`
	Memory         string   `json:"memory,omitempty"`
	Timeout        string   `json:"timeout,omitempty"`
	MaxConcurrency int      `json:"max_concurrency,omitempty"`
	Pin            []string `json:"pin,omitempty"` // fields the optimizer must not change
}

// Spec is the language-neutral description of one function.
type Spec struct {
	CRN        crn.CRN `json:"crn"`
	Name       string  `json:"name"`             // Controller.method or plain function name
	Controller string  `json:"controller"`       // empty for module-level functions
	Prefix     string  `json:"prefix,omitempty"` // controller route prefix
	File       string  `json:"file"`
	Line       int     `json:"line"`
	Args       []Param `json:"args"`
	Return     string  `json:"return,omitempty"`
	// Entries are the triggers. The name is older than the word, and is stored.
	Entries []Binding `json:"entries"`
	// OnSuccess and OnError are where the result of a Run goes. Nil means that the
	// code says nothing. Retries is how often a Run is tried again after an error.
	OnSuccess []Binding `json:"on_success,omitempty"`
	OnError   []Binding `json:"on_error,omitempty"`
	Retries   *int      `json:"retries,omitempty"`
	// Inherited names the options above and below that come from the class alone, where
	// that makes a difference.
	Inherited   []string `json:"inherited,omitempty"`
	Middlewares []string `json:"middlewares,omitempty"`
	// MiddlewareGroups lists the Middlewares that run at the same time.
	MiddlewareGroups [][]string `json:"middleware_groups,omitempty"`
	Auth             string     `json:"auth,omitempty"`
	Isolation        string     `json:"isolation,omitempty"`
	Network          string     `json:"network,omitempty"`
	Optimize         string     `json:"optimize,omitempty"`
	Warm             int        `json:"warm,omitempty"`
	// WarmDeclared tells warm=0 in the code from no value at all.
	WarmDeclared bool `json:"warm_declared,omitempty"`
	// Stateful gives every WebSocket connection an instance of its own.
	Stateful bool `json:"stateful,omitempty"`
	// Cache is how long a reply to a GET may be served again, such as "5m". Vary
	// names the request headers the reply depends on: the function gets no others.
	Cache string   `json:"cache,omitempty"`
	Vary  []string `json:"vary,omitempty"`
	// Description is the function's documentation in the code.
	Description string `json:"description,omitempty"`
	// Visibility and Scopes are written as in the code until the pipeline
	// checks them. Nil means that the code says nothing, unlike an empty list.
	Visibility []string `json:"visibility,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
	// Attributes are for outside projects: stored, never interpreted. Keys may
	// have dots until the pipeline normalizes them.
	Attributes  map[string]any `json:"attributes,omitempty"`
	Resources   Resources      `json:"resources,omitempty"`
	RenamedFrom string         `json:"renamed_from,omitempty"`
	ID          string         `json:"id,omitempty"` // explicit uuid pinned in code
	// Workflow makes a workflow of the function. One without Code has no image: Cactus
	// itself goes through its steps.
	Workflow *Workflow `json:"workflow,omitempty"`
}

// Workflow is several calls whose progress is saved.
type Workflow struct {
	// Code says that the function decides about the steps while it runs.
	Code  bool   `json:"code,omitempty"`
	Steps []Step `json:"steps,omitempty"`
	// Output is the result: a value with ${expressions} in it.
	Output json.RawMessage `json:"output,omitempty"`
}

// Step is one call or wait of a workflow.
type Step struct {
	Name string `json:"name"`
	Line int    `json:"line,omitempty"`
	// After are the steps that must be done first.
	After []string `json:"after,omitempty"`
	// If is an expression. The step is skipped, and counts as done, when it is false.
	If string `json:"if,omitempty"`
	// Call is a function of the project, and Input a value with ${expressions} in it.
	// Without one the function gets the input of the workflow.
	Call    string          `json:"call,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	Retries *int            `json:"retries,omitempty"`
	WaitFor *WaitFor        `json:"wait_for,omitempty"`
	// OnError is the step that runs when this one fails, and only then.
	OnError string `json:"on_error,omitempty"`
}

// WaitFor is an event that someone sends to the Run of a workflow.
type WaitFor struct {
	Event   string `json:"event"`
	Timeout string `json:"timeout,omitempty"` // that of the workflow when empty
}

// Graph reports whether the spec is a workflow without code of its own.
func (s Spec) Graph() bool { return s.Workflow != nil && !s.Workflow.Code }

// Controller is a class whose methods are functions, or one function of no class.
type Controller struct {
	Name string `json:"name"`
	// Defaults are the options of the class. Inherit hands them to the methods; the
	// other fields of the Spec are not used.
	Defaults Spec   `json:"defaults"`
	Children []Spec `json:"children"`
}

// Result is what an Analyzer returns for a source tree.
type Result struct {
	Controllers []Controller `json:"controllers"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	// Modules are the source files by path. Whatever else the project has is data,
	// which any function may read. Always are modules that the runtime loads itself.
	Modules map[string]Module `json:"modules,omitempty"`
	Always  []string          `json:"always,omitempty"`
}

// Functions flattens the tree.
func (r Result) Functions() []Spec {
	var out []Spec
	for _, c := range r.Controllers {
		out = append(out, c.Children...)
	}
	return out
}
