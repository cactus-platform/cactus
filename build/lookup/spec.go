// Package lookup finds cactuized functions in a source tree (FunctionLookup).
// Language analyzers emit the language-neutral Spec defined here.
package lookup

import "github.com/cactus-platform/cactus/id/crn"

// Param is one argument of a function.
type Param struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // string, number, bool, object, array
	Required bool   `json:"required"`
}

// Binding is an entry or exit point declaration, e.g. http POST /orders or kafka orders.in.
type Binding struct {
	Kind   string            `json:"kind"` // http, websocket, graphql, cli, kafka, cron, webhook, queue, grpc, response, function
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
	CRN         crn.CRN   `json:"crn"`
	Name        string    `json:"name"`             // Controller.method or plain function name
	Controller  string    `json:"controller"`       // empty for module-level functions
	Prefix      string    `json:"prefix,omitempty"` // controller route prefix
	File        string    `json:"file"`
	Line        int       `json:"line"`
	Args        []Param   `json:"args"`
	Return      string    `json:"return,omitempty"`
	Entries     []Binding `json:"entries"`
	Exits       []Binding `json:"exits,omitempty"`
	OnError     []Binding `json:"on_error,omitempty"`
	Pre         []string  `json:"pre,omitempty"`
	Post        []string  `json:"post,omitempty"`
	Middlewares []string  `json:"middlewares,omitempty"`
	// MiddlewareGroups lists the Middlewares that run at the same time.
	MiddlewareGroups [][]string `json:"middleware_groups,omitempty"`
	Then             []string   `json:"then,omitempty"`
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
}

// Controller is a tree node: a class whose methods are functions.
type Controller struct {
	Name        string   `json:"name"`
	Prefix      string   `json:"prefix,omitempty"`
	Middlewares []string `json:"middlewares,omitempty"`
	Pre         []string `json:"pre,omitempty"`
	Children    []Spec   `json:"children"`
}

// Result is what an Analyzer returns for a source tree.
type Result struct {
	Controllers []Controller `json:"controllers"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// Functions flattens the tree.
func (r Result) Functions() []Spec {
	var out []Spec
	for _, c := range r.Controllers {
		out = append(out, c.Children...)
	}
	return out
}
