package projectsync

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

const maxWebhookBody = 5 << 20 // GitHub caps deliveries at 25 MB; refs events are far smaller

// GitHub normalizes GitHub webhook deliveries.
type GitHub struct{}

func (GitHub) Provider() string { return "github" }

// Sign returns the X-Hub-Signature-256 value for body (used by tests and tooling).
func Sign(secret, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

type ghRepo struct {
	FullName string `json:"full_name"`
	Name     string `json:"name"`
	Owner    struct {
		Login string `json:"login"`
	} `json:"owner"`
}

func (g ghRepo) repo() Repo {
	owner := g.Owner.Login
	name := g.Name
	if i := strings.IndexByte(g.FullName, '/'); i > 0 {
		owner, name = g.FullName[:i], g.FullName[i+1:]
	}
	return Repo{Provider: "github", Owner: owner, Name: name}
}

type ghPush struct {
	Ref        string `json:"ref"`
	After      string `json:"after"`
	Deleted    bool   `json:"deleted"`
	Repository ghRepo `json:"repository"`
}

type ghPullRequest struct {
	Action      string `json:"action"`
	Number      int    `json:"number"`
	Repository  ghRepo `json:"repository"`
	PullRequest struct {
		Number int  `json:"number"`
		Draft  bool `json:"draft"`
		Merged bool `json:"merged"`
		User   struct {
			Login string `json:"login"`
		} `json:"user"`
		Head struct {
			SHA  string  `json:"sha"`
			Repo *ghRepo `json:"repo"`
		} `json:"head"`
		Base struct {
			Ref  string `json:"ref"`
			Repo ghRepo `json:"repo"`
		} `json:"base"`
	} `json:"pull_request"`
}

// Identify implements Controller.
func (GitHub) Identify(body []byte) (Repo, error) {
	var p struct {
		Repository ghRepo `json:"repository"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return Repo{}, err
	}
	r := p.Repository.repo()
	if r.Owner == "" || r.Name == "" {
		return Repo{}, ErrIgnored
	}
	return r, nil
}

// HandleWebhook implements Controller.
func (GitHub) HandleWebhook(r *http.Request, secret []byte) ([]RefEvent, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxWebhookBody {
		return nil, ErrIgnored
	}
	want := Sign(secret, body)
	got := r.Header.Get("X-Hub-Signature-256")
	if len(secret) == 0 || !hmac.Equal([]byte(want), []byte(got)) {
		return nil, ErrBadSignature
	}
	delivery := r.Header.Get("X-GitHub-Delivery")

	switch r.Header.Get("X-GitHub-Event") {
	case "push":
		var p ghPush
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, err
		}
		ev := RefEvent{Delivery: delivery, Repo: p.Repository.repo(), SHA: p.After, Action: Updated}
		if p.Deleted {
			ev.Action = Deleted
		}
		switch {
		case strings.HasPrefix(p.Ref, "refs/heads/"):
			ev.Kind, ev.Name = Branch, strings.TrimPrefix(p.Ref, "refs/heads/")
		case strings.HasPrefix(p.Ref, "refs/tags/"):
			ev.Kind, ev.Name = Tag, strings.TrimPrefix(p.Ref, "refs/tags/")
		default:
			return nil, ErrIgnored
		}
		return []RefEvent{ev}, nil

	case "pull_request":
		var p ghPullRequest
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, err
		}
		ev := RefEvent{Delivery: delivery, Repo: p.Repository.repo(), Kind: PullRequest, SHA: p.PullRequest.Head.SHA}
		switch p.Action {
		case "opened", "reopened", "synchronize", "ready_for_review":
			ev.Action = Updated
		case "closed":
			ev.Action = Deleted
		default:
			return nil, ErrIgnored
		}
		number := p.Number
		if number == 0 {
			number = p.PullRequest.Number
		}
		fork := p.PullRequest.Head.Repo == nil || p.PullRequest.Head.Repo.FullName != p.PullRequest.Base.Repo.FullName
		ev.PR = &PR{Number: number, Base: p.PullRequest.Base.Ref, Fork: fork, Merged: p.PullRequest.Merged, Draft: p.PullRequest.Draft, Author: p.PullRequest.User.Login}
		return []RefEvent{ev}, nil
	}
	return nil, ErrIgnored // ping and every event we do not act on
}
