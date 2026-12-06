package projectsync

import (
	"fmt"
	"path"
	"sort"
	"time"

	"github.com/cactus-platform/cactus/source/projectconfig"
)

// DefaultPreviewTTL applies when cactus.yaml enables previews without a ttl.
const DefaultPreviewTTL = 72 * time.Hour

// Kind of decision.
type Kind string

const (
	Ignore          Kind = "ignore"           // nothing to do
	Deploy          Kind = "deploy"           // build, then move an environment alias
	RetireEnv       Kind = "retire_env"       // the branch of an environment was deleted
	Release         Kind = "release"          // build, then create an immutable tag alias
	Preview         Kind = "preview"          // build, then create or extend a preview alias
	TeardownPreview Kind = "teardown_preview" // the pull request is closed or merged
)

// Decision is what the platform should do about an event.
type Decision struct {
	Kind        Kind
	Environment string        // Deploy, RetireEnv; the base environment of a Preview
	Version     string        // Release: the tag
	Preview     string        // Preview, TeardownPreview: "<owner>/<project>/<pr>"
	TTL         time.Duration // Preview
	Reason      string        // why an event is ignored
}

// PreviewID names a pull request's preview: "<owner>/<project>/<number>". The
// project is the platform's name for it, so the id can be computed when the PR
// closes, without cactus.yaml.
func PreviewID(owner, project string, pr int) string {
	return fmt.Sprintf("%s/%s/%d", owner, project, pr)
}

// Policy maps refs to environments, versions and previews, from cactus.yaml.
type Policy struct {
	Project      string
	Environments map[string]string // environment -> branch pattern
	TagPattern   string
	Previews     projectconfig.Previews
}

// PolicyFrom builds the policy of a project; project is the platform's name for
// it (cactus.yaml's own project name only names environment variable paths). A project without cactus.yaml
// environments deploys nothing from branches.
func PolicyFrom(project string, cfg *projectconfig.Config) Policy {
	p := Policy{Project: project, Environments: map[string]string{}}
	if cfg == nil {
		return p
	}
	for name, env := range cfg.Environments {
		if env.Branch != "" {
			p.Environments[name] = env.Branch
		}
	}
	p.TagPattern, p.Previews = cfg.Versions.Tags, cfg.Previews
	return p
}

// Decide interprets an event.
func (p Policy) Decide(ev RefEvent) Decision {
	switch ev.Kind {
	case Branch:
		return p.branch(ev)
	case Tag:
		return p.tag(ev)
	case PullRequest:
		return p.pullRequest(ev)
	}
	return Decision{Kind: Ignore, Reason: "unknown ref kind"}
}

func (p Policy) branch(ev RefEvent) Decision {
	env := p.envForBranch(ev.Name)
	if env == "" {
		return Decision{Kind: Ignore, Reason: fmt.Sprintf("branch %q is not mapped to an environment", ev.Name)}
	}
	if ev.Action == Deleted {
		return Decision{Kind: RetireEnv, Environment: env}
	}
	return Decision{Kind: Deploy, Environment: env}
}

// envForBranch is deterministic: when several environments match, the first by name wins.
func (p Policy) envForBranch(branch string) string {
	names := make([]string, 0, len(p.Environments))
	for n := range p.Environments {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if ok, _ := path.Match(p.Environments[n], branch); ok {
			return n
		}
	}
	return ""
}

func (p Policy) tag(ev RefEvent) Decision {
	if p.TagPattern == "" {
		return Decision{Kind: Ignore, Reason: "versions.tags is not configured"}
	}
	if ok, _ := path.Match(p.TagPattern, ev.Name); !ok {
		return Decision{Kind: Ignore, Reason: fmt.Sprintf("tag %q does not match %q", ev.Name, p.TagPattern)}
	}
	if ev.Action == Deleted {
		// Tag aliases are immutable: deleting the git tag never removes a published version.
		return Decision{Kind: Ignore, Reason: "published versions are immutable"}
	}
	return Decision{Kind: Release, Version: ev.Name}
}

func (p Policy) pullRequest(ev RefEvent) Decision {
	if ev.PR == nil {
		return Decision{Kind: Ignore, Reason: "pull request details missing"}
	}
	if !p.Previews.Enabled {
		return Decision{Kind: Ignore, Reason: "previews are disabled"}
	}
	id := PreviewID(ev.Repo.Owner, p.Project, ev.PR.Number)
	if ev.Action == Deleted {
		return Decision{Kind: TeardownPreview, Preview: id}
	}
	if ev.PR.Fork {
		// A fork's code must never run with the project's environment.
		return Decision{Kind: Ignore, Reason: "pull request comes from a fork"}
	}
	if ev.PR.Draft {
		return Decision{Kind: Ignore, Reason: "draft pull request"}
	}
	ttl := DefaultPreviewTTL
	if p.Previews.TTL != "" {
		d, err := time.ParseDuration(p.Previews.TTL)
		if err != nil || d <= 0 {
			return Decision{Kind: Ignore, Reason: fmt.Sprintf("invalid previews.ttl %q", p.Previews.TTL)}
		}
		ttl = d
	}
	env := p.Previews.EnvFrom
	if env == "" {
		env = "staging"
	}
	return Decision{Kind: Preview, Environment: env, Preview: id, TTL: ttl}
}
