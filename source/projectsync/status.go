package projectsync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// State of a commit status.
type State string

const (
	StatePending State = "pending"
	StateSuccess State = "success"
	StateFailure State = "failure"
)

// Status is what Cactus reports about a commit.
type Status struct {
	State       State
	Context     string // e.g. "cactus/prod"
	Description string // one line; providers cap it at 140 characters
	TargetURL   string // where to look at the result
}

// GitHubStatus posts commit statuses through the GitHub API.
type GitHubStatus struct {
	BaseURL string // https://api.github.com by default
	Client  *http.Client
}

// Report posts st on commit sha. It needs a token that can write statuses.
func (g GitHubStatus) Report(ctx context.Context, repo Repo, sha, token string, st Status) error {
	if token == "" {
		return nil // public access cannot write statuses: nothing to do
	}
	base := g.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	desc := []rune(st.Description)
	if len(desc) > 140 {
		desc = append(desc[:137], '.', '.', '.')
	}
	body, _ := json.Marshal(map[string]string{
		"state": string(st.State), "context": st.Context, "description": string(desc), "target_url": st.TargetURL,
	})
	u := fmt.Sprintf("%s/repos/%s/%s/statuses/%s", base, url.PathEscape(repo.Owner), url.PathEscape(repo.Name), url.PathEscape(sha))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	client := g.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("projectsync: reporting status on %s@%s: %w", repo, sha, err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("projectsync: reporting status on %s@%s: status %d", repo, sha, resp.StatusCode)
	}
	return nil
}
