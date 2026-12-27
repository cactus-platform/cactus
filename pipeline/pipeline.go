// Package pipeline wires the stages that turn a Change into built functions:
// config -> runtime discovery -> function lookup -> render -> image build.
// This in-process version runs the stages in sequence behind the same
// interfaces the Kafka-driven version will use.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/trigger"
	"github.com/cactus-platform/cactus/build/workflow"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cactus/source/projectconfig"
)

// Pipeline holds the stage implementations.
type Pipeline struct {
	Recorder  change.Recorder
	Discovery discovery.Runtime
	Lookup    *lookup.Function
	Factory   *factory.Runtime
	Builder   imagebuild.Builder
	// Repository names the image repository of a function, e.g.
	// "localhost:5001/<tenant>/<project>/<function>".
	Repository func(project crn.CRN, projectName, function string) string
	Logs       io.Writer // build logs, may be nil
	// ProjectID returns the permanent id of a project that settings name. Without
	// it, a setting that names a project is an error.
	ProjectID func(ctx context.Context, name string) (string, error)
	// Limit returns what an admin allows the functions of a project, to warn
	// about scopes beyond it. Optional.
	Limit func(ctx context.Context, project string) ([]access.Grant, error)
	// Scheduler says that there is one. Without it nothing starts what is queued, and
	// deploying a function that waits for that is an error.
	Scheduler bool
	// Settings checks the settings of cactus.yaml: what is wrong with them, and
	// which values an admin replaced. Optional.
	Settings func(ctx context.Context, project string, file map[string]string) (problems map[string]string, replaced []string, err error)
}

// Built is one function's outcome.
type Built struct {
	Spec        lookup.Spec
	Image       string
	Digest      string
	Reused      bool
	ContentHash string // the signature: what a version is recognized by
}

// Outcome is the result of processing one Change.
type Outcome struct {
	Change      change.Change
	Config      *projectconfig.Config
	Runtime     discovery.RuntimeSpec
	Functions   []Built
	Diagnostics []string
}

// ErrInvalid is returned when the Change has blocking diagnostics.
var ErrInvalid = errors.New("pipeline: change has errors")

// ErrPlatform marks failures that are not about the project, such as a store that
// does not answer. Their text is for the log of the platform only.
var ErrPlatform = errors.New("pipeline: the platform failed")

func platform(err error) error { return fmt.Errorf("%w: %w", ErrPlatform, err) }

// Option changes how one Change is processed.
type Option func(*options)

type options struct{ rebuild bool }

// Rebuild builds every image again, also of functions that did not change.
func Rebuild() Option { return func(o *options) { o.rebuild = true } }

// Process records src as a Change of project and builds the functions in it that
// changed.
func (p Pipeline) Process(ctx context.Context, project crn.CRN, projectName string, src change.Source, opts ...Option) (Outcome, error) {
	var chosen options
	for _, o := range opts {
		o(&chosen)
	}
	var out Outcome
	ch, err := p.Recorder.Record(ctx, project, src)
	if err != nil {
		return out, platform(err)
	}
	out.Change = ch
	fsys, _, err := src.Snapshot(ctx)
	if err != nil {
		return out, err
	}

	cfg, cds, err := projectconfig.Load(fsys, ".")
	if err != nil {
		return out, err
	}
	out.Config = cfg
	blocking := false
	for _, d := range cds {
		out.Diagnostics = append(out.Diagnostics, fmt.Sprintf("%s: %s [%s] %s", d.File, d.Severity, d.Code, d.Message))
		blocking = blocking || d.Severity == "error"
	}
	if blocking {
		return out, ErrInvalid
	}

	root := cfg.Source.Root
	rt, err := p.Discovery.Discover(fsys, root, cfg.Runtime)
	if err != nil {
		return out, err
	}
	out.Runtime = rt

	res, err := p.Lookup.Find(ctx, rt.Language, fsys, root)
	if err != nil {
		return out, err
	}
	for _, d := range res.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, d.String())
	}
	if lookup.HasErrors(res.Diagnostics) {
		return out, ErrInvalid
	}

	functions := res.Functions()
	declared, found, err := workflow.Find(fsys, root)
	if err != nil {
		return out, err
	}
	functions = append(functions, declared...)
	broken := false
	for _, d := range append(found, workflow.Check(functions)...) {
		out.Diagnostics = append(out.Diagnostics, d.File+": "+d.String())
		broken = broken || d.Severity == lookup.SeverityError
	}
	for _, c := range res.Controllers {
		for _, d := range exposed(c) {
			out.Diagnostics = append(out.Diagnostics, d.File+": "+d.String())
		}
	}
	for _, spec := range functions {
		for _, d := range trigger.Check(spec) {
			out.Diagnostics = append(out.Diagnostics, d.File+": "+d.String())
			broken = broken || d.Severity == lookup.SeverityError
		}
	}
	variables := map[string]bool{}
	for _, vars := range cfg.Env {
		for name := range vars {
			variables[name] = true
		}
	}
	for _, d := range trigger.CheckProject(functions, trigger.Platform{Language: string(rt.Language), Scheduler: p.Scheduler, Variables: variables}) {
		out.Diagnostics = append(out.Diagnostics, d.File+": "+d.String())
		broken = broken || d.Severity == lookup.SeverityError
	}
	set := settings{cfg: cfg, project: project.ID.String(), projectID: func(name string) (string, error) {
		if p.ProjectID == nil {
			return "", fmt.Errorf("the project %q cannot be looked up", name)
		}
		return p.ProjectID(ctx, name)
	}}
	if p.Limit != nil {
		if set.limit, err = p.Limit(ctx, set.project); err != nil {
			return out, platform(err)
		}
	}
	diags := set.configure(functions)
	if len(cfg.Settings) > 0 && p.Settings != nil {
		found, err := p.settings(ctx, set.project, cfg)
		if err != nil {
			return out, platform(err)
		}
		diags = append(diags, found...)
	}
	for _, d := range diags {
		out.Diagnostics = append(out.Diagnostics, d.File+": "+d.String())
	}
	if lookup.HasErrors(diags) || broken {
		return out, ErrInvalid
	}

	omit, diags, err := omitted(fsys, cfg, root, res)
	if err != nil {
		return out, err
	}
	for _, d := range diags {
		out.Diagnostics = append(out.Diagnostics, d.File+": "+d.String())
	}
	if lookup.HasErrors(diags) {
		return out, ErrInvalid
	}
	for _, spec := range functions {
		if spec.Graph() {
			out.Functions = append(out.Functions, Built{Spec: spec, ContentHash: signature("workflow", "", spec)})
			continue
		}
		bc, err := p.Factory.Render(factory.Input{Source: fsys, Runtime: rt, Spec: spec, Omit: omit[spec.File]})
		if err != nil {
			return out, fmt.Errorf("render %s: %w", spec.Name, err)
		}
		built, err := p.Builder.Build(ctx, imagebuild.Request{
			Repository: p.Repository(project, projectName, repoName(spec.Name)),
			Context:    bc,
			Logs:       p.Logs,
			Rebuild:    chosen.rebuild,
		})
		if err != nil {
			return out, fmt.Errorf("build %s: %w", spec.Name, err)
		}
		out.Functions = append(out.Functions, Built{Spec: spec, Image: built.Image, Digest: built.Digest, Reused: built.Reused, ContentHash: signature(bc.Hash, built.Digest, spec)})
	}
	return out, nil
}

// settings checks the settings block of cactus.yaml.
func (p Pipeline) settings(ctx context.Context, project string, cfg *projectconfig.Config) ([]lookup.Diagnostic, error) {
	problems, replaced, err := p.Settings(ctx, project, cfg.SettingValues())
	if err != nil {
		return nil, err
	}
	var out []lookup.Diagnostic
	for _, key := range slices.Sorted(maps.Keys(problems)) {
		out = append(out, lookup.Diagnostic{Severity: lookup.SeverityError, Code: "CFG140", File: configFile, Line: cfg.Settings[key].Line, Message: "settings: " + problems[key]})
	}
	for _, r := range replaced {
		out = append(out, lookup.Diagnostic{Severity: lookup.SeverityWarning, Code: "CFG141", File: configFile, Message: "settings: " + r})
	}
	return out, nil
}

// repoName makes a function name usable in an image repository path.
func repoName(fn string) string {
	return strings.ToLower(strings.ReplaceAll(fn, ".", "-"))
}

// exposed warns about methods that more callers reach than their class says: closing
// a class must not leave a door open unnoticed.
func exposed(c lookup.Controller) []lookup.Diagnostic {
	if c.Defaults.Visibility == nil {
		return nil
	}
	of, err := access.ParseVisibility(c.Defaults.Visibility)
	if err != nil {
		return nil // reported with the methods that inherit it
	}
	var out []lookup.Diagnostic
	for _, s := range c.Children {
		if v, err := access.ParseVisibility(s.Visibility); err == nil && v.Wider(of) {
			out = append(out, lookup.Diagnostic{
				Severity: lookup.SeverityWarning, Code: "CFG138", File: s.File, Line: s.Line,
				Message: fmt.Sprintf("%s is %s, and its class is %s", s.Name, strings.Join(v.Strings(), ", "), strings.Join(of.Strings(), ", ")),
			})
		}
	}
	return out
}
