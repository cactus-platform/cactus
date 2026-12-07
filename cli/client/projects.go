package client

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

// Environment is an environment, tag or preview and the functions it serves.
type Environment struct {
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	UpdatedAt time.Time  `json:"updated_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Functions []Function `json:"functions"`
}

// Function is one function of an environment.
type Function struct {
	Name   string   `json:"name"`
	Routes []string `json:"routes"` // "GET /orders/{id}"
}

// send performs a request with an optional JSON body and decodes the reply into out.
func (c *Client) send(ctx context.Context, method, path string, in, out any) error {
	var body bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&body).Encode(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path), &body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.call(req, out)
}

func projectPath(id string) string { return "/api/v1/repositories/" + url.PathEscape(id) }

// ListProjects lists every project.
func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	var out []Project
	return out, c.send(ctx, http.MethodGet, "/api/v1/repositories/", nil, &out)
}

// CreateProject creates a project without code.
func (c *Client) CreateProject(ctx context.Context, name string) (Project, error) {
	var out struct {
		Repository Project `json:"repository"`
	}
	return out.Repository, c.send(ctx, http.MethodPost, "/api/v1/repositories/", map[string]string{"name": name}, &out)
}

// RenameProject changes the name of a project.
func (c *Client) RenameProject(ctx context.Context, id, name string) (Project, error) {
	var out Project
	return out, c.send(ctx, http.MethodPatch, projectPath(id), map[string]string{"name": name}, &out)
}

// DeleteProject deletes a project and everything it owns. force deletes it even
// while a build is running.
func (c *Client) DeleteProject(ctx context.Context, id string, force bool) error {
	path := projectPath(id)
	if force {
		path += "?force=true"
	}
	return c.send(ctx, http.MethodDelete, path, nil, nil)
}

// Environments lists what a project serves.
func (c *Client) Environments(ctx context.Context, id string) ([]Environment, error) {
	var out []Environment
	return out, c.send(ctx, http.MethodGet, projectPath(id)+"/environments", nil, &out)
}
