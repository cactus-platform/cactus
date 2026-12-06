package envconn

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var githubVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// GitHub reads GitHub Actions variables of the repository a project is bound
// to: the variable of the matching GitHub environment first, then the
// repository's own. GitHub never returns secret values through its API, so only
// variables can be read; secrets belong in the platform store.
//
// References look like { from: github, name: FEATURE_X } and live at
// <project>/<environment>/<NAME>, so the project and the environment come from
// the path. Remote and Token are looked up per project, never taken from the config.
type GitHub struct {
	BaseURL string // default https://api.github.com
	Client  *http.Client
	// Remote returns the owner and repository the project is bound to.
	Remote func(ctx context.Context, project string) (owner, repo string, err error)
	// Token returns the access token stored for the project.
	Token func(ctx context.Context, project string) (string, error)
}

// Kind implements Connector.
func (g *GitHub) Kind() string { return "github" }

// Resolve implements Connector.
func (g *GitHub) Resolve(ctx context.Context, ref Ref) (Value, error) {
	parts := strings.Split(ref.Path, "/")
	if len(parts) < 2 {
		return Value{}, fmt.Errorf("%w: github references live at <project>/<environment>/<NAME>", ErrNotFound)
	}
	project, environment := parts[0], parts[1]
	name := ref.Name
	if name == "" {
		name = parts[len(parts)-1]
	}
	if !githubVarName.MatchString(name) {
		return Value{}, fmt.Errorf("%w: %q is not a variable name", ErrNotFound, name)
	}
	owner, repo, err := g.Remote(ctx, project)
	if err != nil {
		return Value{}, fmt.Errorf("%w: the project is not bound to a repository", ErrNotFound)
	}
	token, err := g.Token(ctx, project)
	if err != nil {
		return Value{}, fmt.Errorf("%w: no access token for the repository", ErrDenied)
	}
	base := strings.TrimRight(g.BaseURL, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	repoURL := base + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
	for _, u := range []string{
		repoURL + "/environments/" + url.PathEscape(environment) + "/variables/" + url.PathEscape(name),
		repoURL + "/actions/variables/" + url.PathEscape(name),
	} {
		v, err := g.get(ctx, u, token)
		if err == ErrNotFound {
			continue
		}
		return v, err
	}
	return Value{}, ErrNotFound
}

func (g *GitHub) get(ctx context.Context, u, token string) (Value, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Value{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	client := g.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Value{}, fmt.Errorf("envconn: github: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return Value{}, ErrNotFound
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return Value{}, ErrDenied
	case resp.StatusCode/100 != 2:
		return Value{}, fmt.Errorf("envconn: github returned %d", resp.StatusCode)
	}
	var doc struct {
		Value     string `json:"value"`
		UpdatedAt string `json:"updated_at"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return Value{}, fmt.Errorf("envconn: bad github response")
	}
	return Value{Data: doc.Value, Version: doc.UpdatedAt}, nil
}
