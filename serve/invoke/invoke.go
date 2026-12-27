// Package invoke resolves an incoming request to a function version and runs it.
package invoke

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/cactus-platform/cactus/settings"
)

// Aliases resolves an alias name to the release it serves (catalog.Catalog).
type Aliases interface {
	Lookup(ctx context.Context, project crn.CRN, alias string) (catalog.Alias, catalog.Release, error)
}

// Releases finds a release that no alias may serve any more (catalog.Catalog).
type Releases interface {
	Release(ctx context.Context, id crn.CRN) (catalog.Release, error)
}

// Versions loads the function versions of a release as route targets.
type Versions interface {
	Targets(ctx context.Context, release catalog.Release) ([]endpoint.Target, error)
}

// Runner executes an event on an instance of a function (sandbox.Pool).
type Runner interface {
	Invoke(ctx context.Context, key string, spec sandbox.LaunchSpec, ev endpoint.Event) (endpoint.Result, sandbox.StartKind, error)
}

// Vars are the resolved environment of an alias.
type Vars struct {
	Env     map[string]string // every variable to inject
	Secrets []string          // values that must never appear in logs or errors
}

// EnvSource provides the environment of an alias (backed by env connectors).
type EnvSource interface {
	// Names lists the variable names of an alias. It must be cheap: no secret is read.
	Names(ctx context.Context, project crn.CRN, alias string) ([]string, error)
	// Resolve fetches the values. It runs once per instance start, never per call.
	Resolve(ctx context.Context, project crn.CRN, alias string) (Vars, error)
	// Fingerprint identifies the current versions of every referenced value. It
	// changes when a secret rotates; it is empty when nothing is referenced.
	Fingerprint(ctx context.Context, project crn.CRN, alias string) (string, error)
}

// Retirer is implemented by runners that can drop idle instances (sandbox.Pool).
type Retirer interface {
	RetireMatching(match func(key string) bool)
}

type fpState struct {
	fp      string
	checked time.Time
}

// Record describes one finished invocation, for telemetry and the optimizer.
type Record struct {
	InvocationID string
	Project      crn.CRN
	Alias        string
	Release      crn.CRN
	Version      crn.CRN
	Function     string
	Start        sandbox.StartKind
	Status       int
	ErrorCode    string
	Duration     time.Duration
}

// Invoker serves requests.
type Invoker struct {
	Aliases  Aliases
	Versions Versions
	// Releases is for the steps of workflows, which stay on the release they began with.
	Releases Releases
	// Start begins the Run of a workflow or a webhook that a request asked for, and answers with its
	// id. Without it requests can start neither.
	Start  func(ctx context.Context, s Start) Response
	Runner Runner
	// Launch tells the runner how to start a version: a pool key and a spec.
	// envNames are the variables the instance will receive (names only).
	Launch func(t endpoint.Target, envNames []string) (key string, spec sandbox.LaunchSpec)
	// Env supplies environment variables and secrets per alias. Optional.
	Env EnvSource
	// Settings returns the numbers that apply to a project. Nil means the defaults.
	Settings func(ctx context.Context, project string) (settings.Set, error)
	// EnvRefresh, when set, replaces the setting env.refresh: how often the versions
	// of an alias's secrets are re-checked. After a rotation, new instances start
	// with the new value within one interval; instances already serving finish
	// their calls first.
	EnvRefresh time.Duration
	// Passes signs what functions prove themselves with. Without a key they get
	// no pass, and can only call what is public.
	Passes pass.Keys
	// Limit returns what an admin allows the functions of a project to do. Nil
	// means access.DefaultLimit for every project.
	Limit func(ctx context.Context, project string) ([]access.Grant, error)
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Restricted reports whether what an alias serves refuses debug calls. Nil
	// means that everything does (the safe default). Elsewhere a debug call needs
	// the setting telemetry.debug_keep, and the right to read the function's logs.
	Restricted func(alias catalog.Alias, release catalog.Release) bool
	// Observe, when set, receives what was measured about every call that found its
	// environment. It must copy what it keeps, and never wait.
	Observe func(*telemetry.Observation)
	// Logs, when set, receives every line a function writes, tagged with the
	// project, function version and invocation that produced it.
	Logs telemetry.Bus
	// Cache keeps the replies of functions that allow it. Without one, every call
	// reaches its function.
	Cache Cache
	// Record receives one Record per call that a function, or the cache for it,
	// answered. Optional.
	Record func(Record)

	warmMu sync.Mutex
	warm   map[string]*warmEnv // "<project>/<alias>" -> what KeepWarm holds

	fps     map[string]fpState // "<project>/<alias>" -> last seen fingerprint
	reds    sync.Map           // pool key -> func(string) string, set when an instance starts
	mu      sync.Mutex
	tables  map[crn.CRN]*endpoint.Table // releases are immutable, so tables are cacheable
	limits  map[string]chan struct{}
	streams map[string]int // open ones, by pool key
	sockets map[string]int // connections of stateful functions, by pool key
	// hookSecrets are what webhooks are signed with, by "<project>/<alias>".
	hookSecrets map[string]hookSecret
	// flights are the calls with a cached function that run now, by cache key.
	flights map[string]*flight
}

// Request is an HTTP-shaped invocation request.
type Request struct {
	Project crn.CRN
	Alias   string
	Method  string
	Path    string // path below the alias, e.g. /orders/42
	// Function, when set, calls a function by its name instead of by a route.
	// Method and Path are then ignored and the payload is its input.
	Function string
	Caller   Caller
	Event    endpoint.Event
	// Settings returns those of the project when the caller has read them already.
	Settings func() (settings.Set, error)
	// Payload, when set, replaces the one of Event. It is read as late as possible,
	// so that loading it can go on in the meantime.
	Payload func() (json.RawMessage, error)
	// Connection is the WebSocket that the call belongs to.
	Connection string
	// Work, when set, is the Run that the call is an attempt at. Method, Path and
	// Function are then ignored.
	Work *Work
}

// Response is the outcome of Invoke.
type Response struct {
	Result  endpoint.Result
	Allowed []string // set with Status 405
	// Cached, when set, is the reply to send instead of Result.
	Cached *Cached
	// Seen is set for debug calls: what their X-ray is made of.
	Seen *telemetry.Observation
	// Refused says that the function was not reached: trying again does no harm.
	Refused bool
	// Target is the function that a Run reached, and Release the one it is of. Nothing
	// ran when it is a workflow without code: whoever asked goes through its steps.
	Target  *endpoint.Target
	Release crn.CRN
}

func fail(status int, code, msg string) Response {
	return Response{Result: endpoint.Result{Status: status, Error: &endpoint.Error{Code: code, Message: msg}}}
}

// Invoke resolves and runs a request. Platform problems are reported as
// Responses (404, 405, 429, 502, 504); only programmer errors return error.
func (i *Invoker) Invoke(ctx context.Context, req Request) (Response, error) {
	if req.Settings == nil {
		req.Settings = i.ReadSettings(ctx, req.Project)
	}
	if req.Event.ID == "" {
		req.Event.ID = crn.NewUUID().String()
	}
	if i.Observe == nil && !req.Event.Debug {
		return i.serve(ctx, req, nil)
	}
	return i.observed(ctx, req)
}

func (i *Invoker) serve(ctx context.Context, req Request, o *telemetry.Observation) (Response, error) {
	f, refused := i.find(ctx, &req, o)
	if refused != nil {
		refused.Refused = true
		return *refused, nil
	}
	if f.route != nil && f.route.Webhook != nil {
		return i.deliver(ctx, req, f, *f.route.Webhook), nil
	}
	if f.target.Spec.Workflow != nil && req.Work == nil {
		return i.start(ctx, req, f), nil
	}
	if f.target.Spec.Graph() {
		return Response{Target: &f.target, Release: f.release}, nil
	}
	resp, err := i.run(ctx, req, f, o)
	if req.Work != nil {
		resp.Target, resp.Release = &f.target, f.release
	}
	return resp, err
}

// found is the function that a request or a trigger starts.
type found struct {
	release crn.CRN
	target  endpoint.Target
	trigger string // the kind that starts it
	alias   catalog.AliasKind
	// route is nil unless a request starts it. Params and path are the parts of the
	// request that the route describes.
	route  *endpoint.Route
	params map[string]string
	path   string
}

// find resolves what a request reaches, and checks that its caller may call it.
// The Response is the answer when it reaches nothing.
func (i *Invoker) find(ctx context.Context, req *Request, o *telemetry.Observation) (found, *Response) {
	no := func(r Response) (found, *Response) { return found{}, &r }
	o.Enter(telemetry.StageResolve)
	alias, release, err := i.Aliases.Lookup(ctx, req.Project, req.Alias)
	switch {
	case errors.Is(err, catalog.ErrNotFound), errors.Is(err, catalog.ErrAliasExpired):
		return no(fail(404, "alias_not_found", "no such environment or version"))
	case err != nil:
		return no(fail(502, "unavailable", "cannot resolve alias"))
	}
	table, err := i.table(ctx, release)
	if err != nil {
		return no(fail(502, "unavailable", "release cannot be served"))
	}

	if req.Work != nil {
		return i.findWork(ctx, alias, release, table, req, o)
	}
	var m endpoint.MatchResult
	if req.Function != "" {
		m.Route = table.Function(req.Function)
	} else {
		m = table.Match(req.Method, req.Path)
	}
	if o != nil {
		o.Release = release.ID
		if m.Route != nil {
			o.Function, o.Version, o.Method, o.Route = m.Route.Target.Spec.Name, m.Route.Target.Version, m.Route.Method, m.Route.Pattern
		}
		o.Debug = (req.Event.Debug || req.Caller.Debug) && i.mayDebug(*req, alias, release, o)
	}
	if m.Route == nil {
		return no(i.wrongMethod(ctx, *req, alias, m))
	}
	o.Enter(telemetry.StageAccess)
	target := m.Route.Target
	if m.Route.Webhook != nil {
		return found{release: release.ID, target: target, alias: alias.Kind, trigger: endpoint.EntryWebhook, route: m.Route}, nil
	}
	d, err := i.decide(ctx, *req, alias, target)
	if o != nil {
		o.Decision = d.Reason
		if p := req.Caller.Subject.Person; o.Debug && p != nil && p.Name != "" {
			o.Decision = strings.ReplaceAll(d.Reason, p.Name, "the caller") // an X-ray does not tell who called
		}
	}
	switch {
	case err != nil:
		log.Printf("access: %s/%s/%s: %v", req.Project.ID, req.Alias, target.Spec.Name, err)
		return no(fail(503, "unavailable", "access cannot be checked"))
	case !d.Allowed:
		log.Printf("access: refused a call by %s: %s", req.Caller.Subject, d.Reason)
		return no(notFound())
	}
	if req.Function != "" {
		var missing string
		if m, missing = m.Route.Fill(req.Event.Payload); missing != "" {
			return no(fail(400, "missing_parameter", "the input needs "+missing))
		}
		req.Method = m.Route.Method
		if req.Method == endpoint.MethodAny {
			req.Method = "POST"
		}
	}
	f := found{release: release.ID, target: target, alias: alias.Kind, trigger: endpoint.EntryHTTP, route: m.Route, params: m.Params, path: m.Path}
	if m.Route.Method == endpoint.MethodWebSocket {
		f.trigger = endpoint.EntryWebSocket
	}
	return f, nil
}

// run calls the function that was found, or answers for it from the cache.
func (i *Invoker) run(ctx context.Context, req Request, f found, o *telemetry.Observation) (Response, error) {
	ev := req.Event
	ev.Seen = o
	ev.Entry, ev.Alias, ev.Params = f.trigger, req.Alias, f.params
	raw := f.route != nil && f.route.Raw
	if raw {
		ev.Payload = nil
	} else if len(ev.Payload) > 0 && !json.Valid(ev.Payload) {
		return fail(400, "invalid_json", "request body must be valid JSON"), nil
	}
	if f.route == nil {
		ev.HTTP = nil
	} else {
		var line endpoint.HTTPRequest
		if ev.HTTP != nil {
			line = *ev.HTTP
		}
		line.Method, line.Path, line.Raw = strings.ToUpper(req.Method), f.path, raw
		if f.trigger == endpoint.EntryWebSocket {
			line.Method = "GET" // what the client sent
		}
		if !raw {
			line.Header, line.Body = nil, nil
		}
		ev.HTTP = &line
	}
	ev.Debug = ev.Debug && o != nil && o.Debug

	o.Enter(telemetry.StageSettings)
	set, err := req.Settings()
	if err != nil {
		log.Printf("settings: %s: %v", req.Project.ID, err)
		return fail(503, "unavailable", "the settings cannot be read"), nil
	}
	if o != nil {
		o.Switches, o.Known = SwitchesOf(set), true
	}
	if set.Has(settings.CallMaxResponse) {
		ev.MaxResponse = set.Int(settings.CallMaxResponse)
	}

	o.Enter(telemetry.StageEnv)
	key, newSpec, err := i.instance(ctx, req.Project, req.Alias, f.target, set)
	if err != nil {
		r := fail(502, "unavailable", "environment cannot be resolved")
		r.Refused = true
		return r, nil
	}
	c := &call{req: req, release: f.release, target: f.target, ev: ev, set: set, key: key, newSpec: newSpec}
	if c.shared() {
		known := ev.Headers["if-none-match"]
		c.anonymize()
		c.ev.Stream = nil                                      // the reply is for more than this caller
		declared, _ := time.ParseDuration(f.target.Spec.Cache) // checked when it was deployed
		if ttl := min(declared, set.Duration(settings.CacheMaxTTL)); ttl > 0 && i.Cache != nil && !ev.Debug {
			return i.throughCache(ctx, c, ttl, known)
		}
	}
	res, err := i.execute(ctx, c)
	return Response{Result: res}, err
}

// execute has an instance serve a call.
func (i *Invoker) execute(ctx context.Context, c *call) (endpoint.Result, error) {
	req, target, set, ev := c.req, c.target, c.set, c.ev
	redact := i.redactor(c.key)
	release, ok := i.acquire(c.key, target.Spec.Resources.MaxConcurrency)
	if !ok {
		return fail(429, "too_many_requests", "function concurrency limit reached").Result, nil
	}
	defer release()
	if ev.Socket != nil {
		if !i.hold(&i.sockets, c.key, set.Int(settings.WebSocketMaxStateful)) {
			return fail(429, "too_many_requests", "too many open connections of this function").Result, nil
		}
		defer i.letGo(i.sockets, c.key)
	}
	if req.Payload != nil {
		var err error
		if ev.Payload, err = req.Payload(); err != nil {
			log.Printf("invoke: %s of %s: %v", target.Spec.Name, req.Project.ID, err)
			return fail(503, "unavailable", "the input cannot be loaded").Result, nil
		}
	}

	timeout := set.Duration(settings.CallTimeout)
	if t := target.Spec.Resources.Timeout; t != "" {
		if d, err := time.ParseDuration(t); err == nil && d > 0 {
			timeout = d
		}
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if len(i.Passes.Current) > 0 {
		var err error
		ev.Identity, err = i.Passes.Sign(pass.Pass{
			Project: req.Project.ID.String(), Environment: req.Alias, Function: target.Spec.Name,
			User: req.Caller.User, Invocation: ev.ID, Trace: req.trace(), Debug: ev.Seen != nil && ev.Seen.Debug, Expires: i.now().Add(timeout + passGrace).Unix(),
			Chain: req.Caller.Chain,
		})
		if err != nil {
			return endpoint.Result{}, err
		}
	} else {
		ev.Identity = ""
	}

	var open *openStream
	if ev.Stream != nil && ev.Socket == nil {
		open = &openStream{Stream: ev.Stream, invoker: i, key: c.key, max: set.Int(settings.StreamMaxOpen), seen: ev.Seen}
		ev.Stream = open
		defer open.done()
	}
	if ev.Seen != nil {
		ev.Seen.Reached, ev.Seen.Timeout = true, timeout
	}
	start := time.Now()
	res, kind, err := i.Runner.Invoke(cctx, c.key, c.newSpec(), ev)
	switch {
	case errors.Is(err, errTooManyStreams):
		res = fail(429, "too_many_requests", "too many open streams of this function").Result
		res.ID = ev.ID
	case res.Streamed && ctx.Err() != nil && (err != nil || res.Error != nil):
		res = endpoint.Result{ID: ev.ID, Status: 499, Streamed: true, Error: &endpoint.Error{Code: "canceled", Message: "the client left"}}
	case err != nil:
		if ev.Seen != nil && ev.Seen.Debug {
			ev.Seen.ErrorText = redact(err.Error())
		}
		res = endpoint.Result{ID: ev.ID, Status: 502, Streamed: res.Streamed, Error: &endpoint.Error{Code: "unavailable", Message: "function is unavailable"}}
		if ev.Debug {
			res.Error.Message = err.Error()
		}
	}
	if most := ev.MaxResponse; most > 0 && size(res) > most {
		log.Printf("invoke: %s of %s answered more than %d bytes (%s)", target.Spec.Name, req.Project.ID, most, settings.CallMaxResponse.Name)
		res = endpoint.Result{ID: ev.ID, Status: 502, Error: &endpoint.Error{Code: "response_too_large", Message: "the function's response is too large"}}
	}
	if res.Error != nil {
		e := *res.Error // copy: never mutate what the runner returned
		e.Message, e.Stack = redact(e.Message), redact(e.Stack)
		if o := ev.Seen; o != nil && o.Debug {
			if o.ErrorText == "" {
				o.ErrorText = e.Message
			}
			o.Stack = e.Stack
		}
		if !ev.Debug {
			e.Stack = "" // defense in depth: stacks never leave without debug
		}
		res.Error = &e
	}
	if ev.Seen != nil {
		ev.Seen.Start = string(kind)
	}
	i.record(c, kind, res, time.Since(start))
	return res, nil
}

func (i *Invoker) record(c *call, kind sandbox.StartKind, res endpoint.Result, took time.Duration) {
	if i.Record == nil {
		return
	}
	rec := Record{
		InvocationID: c.ev.ID, Project: c.req.Project, Alias: c.req.Alias, Release: c.release,
		Version: c.target.Version, Function: c.target.Spec.Name, Start: kind, Status: res.Status,
		Duration: took,
	}
	if res.Error != nil {
		rec.ErrorCode = res.Error.Code
	}
	i.Record(rec)
}

func size(r endpoint.Result) int {
	if r.HTTP != nil {
		return len(r.HTTP.Body)
	}
	return len(r.Payload)
}

// ReadSettings starts reading the settings of a project, and returns how to get
// them. Reading takes a trip to the store, which other work can hide.
func (i *Invoker) ReadSettings(ctx context.Context, project crn.CRN) func() (settings.Set, error) {
	if i.Settings == nil {
		return func() (settings.Set, error) { return settings.Set{}, nil }
	}
	var set settings.Set
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		set, err = i.Settings(ctx, project.ID.String())
	}()
	return func() (settings.Set, error) {
		<-done
		return set, err
	}
}

// instance tells how to run target for an alias: the pool key its instances
// share, and a fresh launch spec per instance (a spec names one container).
func (i *Invoker) instance(ctx context.Context, project crn.CRN, alias string, target endpoint.Target, set settings.Set) (string, func() sandbox.LaunchSpec, error) {
	var envNames []string
	if i.Env != nil {
		var err error
		if envNames, err = i.Env.Names(ctx, project, alias); err != nil {
			return "", nil, err
		}
	}
	key, first := i.Launch(target, envNames)
	var taken atomic.Bool // the first spec names one instance too
	// Instances are never shared between aliases: each has its own environment.
	envID := project.ID.String() + "/" + alias
	key += "@" + envID
	if i.Env != nil && len(envNames) > 0 {
		key += "#" + i.envFingerprint(ctx, project, alias, envID, set.Duration(settings.EnvRefresh))
	}
	return key, func() sandbox.LaunchSpec {
		spec := first
		if taken.Swap(true) {
			_, spec = i.Launch(target, envNames)
		}
		spec.Owner = sandbox.Owner{Project: project.ID.String(), Environment: alias, Function: target.Spec.Name}
		spec.Keep = &sandbox.Keep{MaxIdle: set.Int(settings.PoolMaxIdle), IdleTTL: set.Duration(settings.PoolIdleTTL)}
		if i.Env != nil {
			spec.EnvFunc = func(ctx context.Context) ([]string, error) {
				vars, err := i.Env.Resolve(ctx, project, alias)
				if err != nil {
					return nil, err
				}
				i.reds.Store(key, envconn.Redactor(vars.Secrets))
				out := make([]string, 0, len(vars.Env))
				for k, v := range vars.Env {
					out = append(out, k+"="+v)
				}
				return out, nil
			}
		}
		if i.Logs != nil {
			name, version, redact := target.Spec.Name, target.Version, i.redactor(key)
			spec.LogSink = func(invocation, line string) {
				i.Logs.Publish(telemetry.LogLine{Project: project, Environment: alias, Function: name, Version: version, Invocation: invocation, Level: telemetry.LevelOf(line), Message: redact(line)})
			}
		}
		return spec
	}, nil
}

// redactor removes the secret values of key's instances from a text.
func (i *Invoker) redactor(key string) func(string) string {
	return func(s string) string {
		if f, ok := i.reds.Load(key); ok {
			return f.(func(string) string)(s)
		}
		return s
	}
}

func (i *Invoker) table(ctx context.Context, rel catalog.Release) (*endpoint.Table, error) {
	i.mu.Lock()
	if t, ok := i.tables[rel.ID]; ok {
		i.mu.Unlock()
		return t, nil
	}
	i.mu.Unlock()
	targets, err := i.Versions.Targets(ctx, rel)
	if err != nil {
		return nil, err
	}
	t, err := endpoint.Compile(targets)
	if err != nil {
		return nil, fmt.Errorf("compile release %s: %w", rel.ID, err)
	}
	i.mu.Lock()
	if i.tables == nil {
		i.tables = map[crn.CRN]*endpoint.Table{}
	}
	i.tables[rel.ID] = t
	i.mu.Unlock()
	return t, nil
}

// acquire takes a concurrency slot for key; max <= 0 means unlimited.
func (i *Invoker) acquire(key string, max int) (release func(), ok bool) {
	if max <= 0 {
		return func() {}, true
	}
	i.mu.Lock()
	if i.limits == nil {
		i.limits = map[string]chan struct{}{}
	}
	ch, exists := i.limits[key]
	if !exists || cap(ch) != max {
		ch = make(chan struct{}, max)
		i.limits[key] = ch
	}
	i.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, true
	default:
		return nil, false
	}
}

// envFingerprint returns the cached fingerprint of an alias's secrets,
// refreshing it at most once per ttl. When it changes, idle instances
// started with the old values are retired. A failing check keeps the last known
// fingerprint: a connector outage must not take serving down.
func (i *Invoker) envFingerprint(ctx context.Context, project crn.CRN, alias, envID string, ttl time.Duration) string {
	if i.EnvRefresh != 0 {
		ttl = i.EnvRefresh
	}
	now := i.now
	i.mu.Lock()
	st, known := i.fps[envID]
	i.mu.Unlock()
	if known && now().Sub(st.checked) < ttl {
		return st.fp
	}
	fp, err := i.Env.Fingerprint(ctx, project, alias)
	if err != nil {
		if known {
			return st.fp
		}
		return ""
	}
	i.mu.Lock()
	if i.fps == nil {
		i.fps = map[string]fpState{}
	}
	i.fps[envID] = fpState{fp: fp, checked: now()}
	i.mu.Unlock()
	if known && st.fp != fp {
		old := "@" + envID + "#" + st.fp
		match := func(k string) bool { return strings.HasSuffix(k, old) }
		if r, ok := i.Runner.(Retirer); ok {
			r.RetireMatching(match)
		}
		i.reds.Range(func(k, _ any) bool {
			if match(k.(string)) {
				i.reds.Delete(k)
			}
			return true
		})
	}
	return fp
}
