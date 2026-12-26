// Package client talks to the Cactus API.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client calls the API at BaseURL.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Token   string // sent as a bearer token when set
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

func (c *Client) do(req *http.Request) (*http.Response, error) {
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	return c.http().Do(req)
}

func (c *Client) url(path string) string { return strings.TrimRight(c.BaseURL, "/") + path }

// APIError is an error answered by the API.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s (%d): %s", e.Code, e.Status, e.Message)
	}
	return fmt.Sprintf("api answered %d", e.Status)
}

type envelope struct {
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// call performs req and decodes the envelope's data into out.
func (c *Client) call(req *http.Request, out any) error {
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var env envelope
	_ = json.Unmarshal(body, &env)
	if resp.StatusCode/100 != 2 {
		e := &APIError{Status: resp.StatusCode}
		if env.Error != nil {
			e.Code, e.Message = env.Error.Code, env.Error.Message
		}
		return e
	}
	if out != nil && len(env.Data) > 0 {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

// Project is what the API reports about an uploaded project.
type Project struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Upload sends a zip archive. With an empty id a new project named name is
// created; otherwise a new revision of project id is uploaded.
func (c *Client) Upload(ctx context.Context, name, id string, archive io.Reader) (Project, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if id != "" {
		_ = mw.WriteField("platform.cactus.repository.id", id)
	} else {
		_ = mw.WriteField("platform.cactus.repository.name", name)
	}
	fw, err := mw.CreateFormFile("platform.cactus.repository.source", "source.zip")
	if err != nil {
		return Project{}, err
	}
	if _, err := io.Copy(fw, archive); err != nil {
		return Project{}, err
	}
	mw.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/api/v1/repositories/"), &body)
	if err != nil {
		return Project{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	var out struct {
		Status     string  `json:"status"`
		Repository Project `json:"repository"`
	}
	if err := c.call(req, &out); err != nil {
		return Project{}, err
	}
	p := out.Repository
	if p.Status == "" {
		p.Status = out.Status
	}
	return p, nil
}

// Status returns a project with its current build status.
func (c *Client) Status(ctx context.Context, id string) (Project, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/api/v1/repositories/"+url.PathEscape(id)), nil)
	if err != nil {
		return Project{}, err
	}
	var p Project
	return p, c.call(req, &p)
}

// WaitReady polls until the project's build finishes. It returns an error when
// the build failed or ctx ended; progress is called with each new status.
func (c *Client) WaitReady(ctx context.Context, id string, every time.Duration, progress func(status string)) error {
	last := ""
	for {
		p, err := c.Status(ctx, id)
		if err != nil {
			return err
		}
		if p.Status != last {
			last = p.Status
			if progress != nil {
				progress(p.Status)
			}
		}
		switch p.Status {
		case "ready":
			return nil
		case "failed":
			return errors.New("the build failed (see the API logs or the commit status for the reason)")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

// Bind ties a project to a repository at a git provider.
func (c *Client) Bind(ctx context.Context, id, provider, owner, name string) error {
	b, _ := json.Marshal(map[string]string{"provider": provider, "owner": owner, "name": name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url("/api/v1/bindings/"+url.PathEscape(id)), bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.call(req, nil)
}

// Reply is the answer of a function.
type Reply struct {
	Status       int
	InvocationID string
	Xray         bool // a debug call whose X-ray can be read
}

// Invoke calls a function through the gateway. alias may be "prod", a tag, or
// "preview/<owner>/<name>/<pr>". The body goes to out as it arrives: a stream
// lasts for as long as the function allows.
func (c *Client) Invoke(ctx context.Context, project, alias, method, path string, payload []byte, debug bool, out io.Writer) (Reply, error) {
	u := c.url("/run/" + url.PathEscape(project) + "/" + strings.Trim(alias, "/") + "/" + strings.TrimLeft(path, "/"))
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
	if err != nil {
		return Reply{}, err
	}
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if debug {
		req.Header.Set("X-Cactus-Debug", "1")
	}
	patient := *c
	if patient.HTTP == nil {
		patient.HTTP = &http.Client{}
	}
	resp, err := patient.do(req)
	if err != nil {
		return Reply{}, err
	}
	defer resp.Body.Close()
	r := Reply{Status: resp.StatusCode, InvocationID: resp.Header.Get("X-Cactus-Invocation-Id"), Xray: resp.Header.Get("X-Cactus-Xray") != ""}
	if _, err := io.Copy(out, resp.Body); err != nil {
		return r, fmt.Errorf("the reply is not complete: %w", err)
	}
	return r, nil
}

// LogLine is one line of function output.
type LogLine struct {
	Seq         uint64    `json:"seq"`
	Time        time.Time `json:"time"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Version     string    `json:"version"`
	Invocation  string    `json:"invocation"`
	Level       string    `json:"level,omitempty"`
	Message     string    `json:"message"`
}

// LogFilter selects log lines.
type LogFilter struct {
	Project, Environment, Function, Invocation, Contains, Level string
	Backlog                                                     int
}

func (f LogFilter) query() string {
	q := url.Values{}
	for k, v := range map[string]string{"project": f.Project, "environment": f.Environment, "level": f.Level, "function": f.Function, "invocation": f.Invocation, "contains": f.Contains} {
		if v != "" {
			q.Set(k, v)
		}
	}
	q.Set("backlog", strconv.Itoa(f.Backlog))
	return q.Encode()
}

// Logs streams log lines to emit. With follow it keeps going and reconnects,
// resuming after the last line it saw; without it, it returns once the backlog
// has been delivered and the stream is quiet for idle.
func (c *Client) Logs(ctx context.Context, f LogFilter, follow bool, idle time.Duration, emit func(LogLine)) error {
	var last uint64
	backoff := 500 * time.Millisecond
	for {
		err := c.stream(ctx, f, last, follow, idle, func(l LogLine) {
			last = l.Seq
			emit(l)
		})
		if !follow {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		var api *APIError
		if errors.As(err, &api) && api.Status/100 == 4 {
			return err // a bad request will not get better
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		if backoff < 8*time.Second {
			backoff *= 2
		}
		f.Backlog = 0 // the resume point replaces the backlog
	}
}

func (c *Client) stream(ctx context.Context, f LogFilter, after uint64, follow bool, idle time.Duration, emit func(LogLine)) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(sctx, http.MethodGet, c.url("/api/v1/logs?"+f.query()), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if after > 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatUint(after, 10))
	}
	hc := *c.http()
	hc.Timeout = 0 // a stream has no overall deadline
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		var env envelope
		_ = json.Unmarshal(b, &env)
		e := &APIError{Status: resp.StatusCode}
		if env.Error != nil {
			e.Code, e.Message = env.Error.Code, env.Error.Message
		}
		return e
	}

	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-sctx.Done():
				return
			}
		}
		scanErr <- sc.Err()
		close(lines)
	}()

	var timer <-chan time.Time
	if !follow {
		timer = time.After(idle)
	}
	for {
		select {
		case ln, ok := <-lines:
			if !ok {
				if err := <-scanErr; err != nil && !errors.Is(err, context.Canceled) {
					return err
				}
				return io.EOF // the server closed the stream
			}
			if !strings.HasPrefix(ln, "data: ") {
				continue
			}
			var l LogLine
			if json.Unmarshal([]byte(strings.TrimPrefix(ln, "data: ")), &l) == nil {
				emit(l)
				if !follow {
					timer = time.After(idle)
				}
			}
		case <-timer:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// Token describes an API token. Secret is only set by CreateToken.
type Token struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Prefix    string   `json:"prefix"`
	Scopes    []string `json:"scopes"`
	Project   string   `json:"project"`
	Revoked   bool     `json:"revoked"`
	ExpiresAt string   `json:"expires_at"`
	Secret    string   `json:"token"`
}

// TokenRequest creates a token.
type TokenRequest struct {
	Name      string   `json:"name"`
	Scopes    []string `json:"scopes"`
	Project   string   `json:"project,omitempty"`
	ExpiresIn string   `json:"expires_in,omitempty"`
}

// CreateToken creates a token; the secret is only returned here.
func (c *Client) CreateToken(ctx context.Context, in TokenRequest) (Token, error) {
	b, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/api/v1/tokens/"), bytes.NewReader(b))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	var t Token
	return t, c.call(req, &t)
}

// ListTokens lists tokens (never their secrets).
func (c *Client) ListTokens(ctx context.Context) ([]Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/api/v1/tokens/"), nil)
	if err != nil {
		return nil, err
	}
	var out []Token
	return out, c.call(req, &out)
}

// RevokeToken revokes a token.
func (c *Client) RevokeToken(ctx context.Context, id string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.url("/api/v1/tokens/"+url.PathEscape(id)), nil)
	if err != nil {
		return err
	}
	return c.call(req, nil)
}

// EnvNames lists the variable names stored for an environment (never values).
func (c *Client) EnvNames(ctx context.Context, project, environment string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/api/v1/env/"+url.PathEscape(project)+"/"+url.PathEscape(environment)), nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Names []string `json:"names"`
	}
	return out.Names, c.call(req, &out)
}

// SetEnv stores a variable and returns its new version.
func (c *Client) SetEnv(ctx context.Context, project, environment, name, value string) (string, error) {
	b, _ := json.Marshal(map[string]string{"value": value})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url("/api/v1/env/"+url.PathEscape(project)+"/"+url.PathEscape(environment)+"/"+url.PathEscape(name)), bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		Version string `json:"version"`
	}
	return out.Version, c.call(req, &out)
}

// UnsetEnv removes a variable.
func (c *Client) UnsetEnv(ctx context.Context, project, environment, name string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.url("/api/v1/env/"+url.PathEscape(project)+"/"+url.PathEscape(environment)+"/"+url.PathEscape(name)), nil)
	if err != nil {
		return err
	}
	return c.call(req, nil)
}

// RetireEnv retires an environment, and with purge also deletes its secrets.
// It returns how many secrets were removed.
func (c *Client) RetireEnv(ctx context.Context, project, environment string, purge bool) (int, error) {
	u := c.url("/api/v1/env/" + url.PathEscape(project) + "/" + url.PathEscape(environment))
	if purge {
		u += "?secrets=true"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return 0, err
	}
	var out struct {
		Removed int `json:"secrets_removed"`
	}
	return out.Removed, c.call(req, &out)
}
