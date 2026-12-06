package envconn

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Manager is implemented by connectors whose values the platform may manage.
// Read-only connectors (a customer's Vault, GitHub variables) do not implement it.
type Manager interface {
	// Write stores value at ref and returns its new version.
	Write(ctx context.Context, ref Ref, value string) (version string, err error)
	// Delete removes the value and its history. Deleting a missing value is not an error.
	Delete(ctx context.Context, ref Ref) error
	// List returns the names stored directly below prefix, sorted.
	List(ctx context.Context, prefix string) ([]string, error)
}

func (k *KV2) mount() string {
	if k.Mount == "" {
		return "secret"
	}
	return k.Mount
}

// call performs one request against the KV v2 API and returns status and body.
func (k *KV2) call(ctx context.Context, method, route string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(k.Address, "/")+"/v1/"+url.PathEscape(k.mount())+"/"+route, rd)
	if err != nil {
		return 0, nil, err
	}
	token, err := k.Token(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("envconn: token: %w", err)
	}
	req.Header.Set("X-Vault-Token", token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if k.Namespace != "" {
		req.Header.Set("X-Vault-Namespace", k.Namespace)
	}
	client := k.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("envconn: %s: %w", k.Kind(), err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, nil
}

func (k *KV2) status(code int) error {
	switch {
	case code/100 == 2:
		return nil
	case code == http.StatusNotFound:
		return ErrNotFound
	case code == http.StatusForbidden || code == http.StatusUnauthorized:
		return ErrDenied
	}
	return fmt.Errorf("envconn: %s returned %d", k.Kind(), code)
}

// Write implements Manager. It replaces the whole secret at the path, so it is
// meant for the platform's one-value-per-path layout.
func (k *KV2) Write(ctx context.Context, ref Ref, value string) (string, error) {
	key := ref.Key
	if key == "" {
		key = "value"
	}
	code, body, err := k.call(ctx, http.MethodPost, "data/"+strings.TrimLeft(ref.Path, "/"), map[string]any{"data": map[string]string{key: value}})
	if err != nil {
		return "", err
	}
	if err := k.status(code); err != nil {
		return "", err
	}
	var doc struct {
		Data struct {
			Version int `json:"version"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return "", fmt.Errorf("envconn: bad %s response", k.Kind())
	}
	return strconv.Itoa(doc.Data.Version), nil
}

// Delete implements Manager.
func (k *KV2) Delete(ctx context.Context, ref Ref) error {
	code, _, err := k.call(ctx, http.MethodDelete, "metadata/"+strings.TrimLeft(ref.Path, "/"), nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound {
		return nil
	}
	return k.status(code)
}

// List implements Manager.
func (k *KV2) List(ctx context.Context, prefix string) ([]string, error) {
	code, body, err := k.call(ctx, http.MethodGet, "metadata/"+strings.Trim(prefix, "/")+"?list=true", nil)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound {
		return nil, nil
	}
	if err := k.status(code); err != nil {
		return nil, err
	}
	var doc struct {
		Data struct {
			Keys []string `json:"keys"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, fmt.Errorf("envconn: bad %s response", k.Kind())
	}
	out := doc.Data.Keys[:0]
	for _, key := range doc.Data.Keys {
		if !strings.HasSuffix(key, "/") { // sub-directories are not values
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Write implements Manager.
func (m *Memory) Write(_ context.Context, ref Ref, value string) (string, error) {
	m.Set(ref, value)
	m.mu.Lock()
	defer m.mu.Unlock()
	ref.Version = ""
	return m.values[ref].Version, nil
}

// Delete implements Manager.
func (m *Memory) Delete(_ context.Context, ref Ref) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ref.Version = ""
	delete(m.values, ref)
	return nil
}

// List implements Manager.
func (m *Memory) List(_ context.Context, prefix string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix = strings.Trim(prefix, "/") + "/"
	seen := map[string]bool{}
	for ref := range m.values {
		if rest, ok := strings.CutPrefix(ref.Path, prefix); ok && rest != "" && !strings.Contains(rest, "/") {
			seen[rest] = true
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}
