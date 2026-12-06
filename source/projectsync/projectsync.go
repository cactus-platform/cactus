// Package projectsync keeps a project in sync with its remote git repository.
// Providers (GitHub, GitLab, ...) turn webhook deliveries into provider-neutral
// RefEvents; a Policy decides what each event means for the project.
package projectsync

import (
	"errors"
	"net/http"
)

// Errors returned by controllers.
var (
	ErrBadSignature = errors.New("projectsync: invalid webhook signature")
	ErrIgnored      = errors.New("projectsync: event is not relevant") // not a failure: acknowledge and drop
)

// RefKind is what a ref points at.
type RefKind string

const (
	Branch      RefKind = "branch"
	Tag         RefKind = "tag"
	PullRequest RefKind = "pull_request"
)

// Action is what happened to the ref.
type Action string

const (
	Updated Action = "updated" // created, pushed to, opened, reopened or synchronized
	Deleted Action = "deleted" // deleted, closed or merged
)

// Repo identifies a repository at a provider.
type Repo struct {
	Provider string // "github", "gitlab"
	Owner    string // user or organization
	Name     string
}

func (r Repo) String() string { return r.Provider + ":" + r.Owner + "/" + r.Name }

// PR describes a pull or merge request.
type PR struct {
	Number int
	Base   string // target branch
	Fork   bool   // the head lives in another repository
	Merged bool
	Draft  bool
	Author string
}

// RefEvent is one normalized change of a ref.
type RefEvent struct {
	Delivery string // provider delivery id, for deduplication
	Repo     Repo
	Kind     RefKind
	Name     string // branch or tag name (empty for pull requests)
	SHA      string // commit to build (the head of a pull request)
	Action   Action
	PR       *PR
}

// Controller adapts one provider.
type Controller interface {
	Provider() string
	// Identify reads which repository a delivery is about, WITHOUT trusting it:
	// the result only selects which secret to verify the signature with.
	Identify(body []byte) (Repo, error)
	// HandleWebhook verifies the delivery against secret and normalizes it. It
	// returns ErrBadSignature for a delivery that is not authentic and
	// ErrIgnored for authentic ones that carry nothing to act on.
	HandleWebhook(r *http.Request, secret []byte) ([]RefEvent, error)
}

// Registry maps provider names to controllers, so supporting another provider
// is one more registration and no pipeline change.
type Registry map[string]Controller

// Register adds a controller.
func (r Registry) Register(c Controller) { r[c.Provider()] = c }
