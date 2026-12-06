package projectsync

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const maxArchive = 256 << 20

// GitHubFetcher downloads the archive of a commit through the GitHub API.
type GitHubFetcher struct {
	BaseURL string // https://api.github.com by default
	Client  *http.Client
}

// Fetch returns the ZIP archive of sha. token may be empty for public repositories.
// The caller closes the result.
func (f GitHubFetcher) Fetch(ctx context.Context, repo Repo, sha, token string) (io.ReadCloser, error) {
	base := f.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	u := fmt.Sprintf("%s/repos/%s/%s/zipball/%s", base, url.PathEscape(repo.Owner), url.PathEscape(repo.Name), url.PathEscape(sha))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("projectsync: fetching %s@%s: %w", repo, sha, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
			return nil, fmt.Errorf("projectsync: %s@%s not accessible (status %d): check the repository access token", repo, sha, resp.StatusCode)
		}
		return nil, fmt.Errorf("projectsync: fetching %s@%s: status %d", repo, sha, resp.StatusCode)
	}
	return limited{io.LimitReader(resp.Body, maxArchive), resp.Body}, nil
}

type limited struct {
	io.Reader
	io.Closer
}
