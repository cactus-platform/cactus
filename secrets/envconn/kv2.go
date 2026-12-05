package envconn

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// KV2 reads from a KV version 2 secrets engine. OpenBao and HashiCorp Vault
// share this API, so one implementation serves both ("openbao" and "vault").
type KV2 struct {
	Type      string // "openbao" (default) or "vault", reported by Kind
	Address   string // https://bao.example:8200
	Mount     string // secrets engine mount, "secret" by default
	Namespace string // optional X-Vault-Namespace (per-tenant isolation)
	// Token supplies the credential for each request, so short-lived tokens
	// (kubernetes or JWT auth) can be refreshed by the caller.
	Token  func(ctx context.Context) (string, error)
	Client *http.Client
}

func (k *KV2) Kind() string {
	if k.Type == "" {
		return "openbao"
	}
	return k.Type
}

// Resolve implements Connector.
func (k *KV2) Resolve(ctx context.Context, ref Ref) (Value, error) {
	mount := k.Mount
	if mount == "" {
		mount = "secret"
	}
	key := ref.Key
	if key == "" {
		key = "value"
	}
	u := strings.TrimRight(k.Address, "/") + "/v1/" + url.PathEscape(mount) + "/data/" + strings.TrimLeft(ref.Path, "/")
	if ref.Version != "" {
		u += "?version=" + url.QueryEscape(ref.Version)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Value{}, err
	}
	token, err := k.Token(ctx)
	if err != nil {
		return Value{}, fmt.Errorf("envconn: token: %w", err)
	}
	req.Header.Set("X-Vault-Token", token)
	if k.Namespace != "" {
		req.Header.Set("X-Vault-Namespace", k.Namespace)
	}
	client := k.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Value{}, fmt.Errorf("envconn: %s: %w", k.Kind(), err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return Value{}, ErrNotFound
	case http.StatusForbidden, http.StatusUnauthorized:
		return Value{}, ErrDenied
	default:
		return Value{}, fmt.Errorf("envconn: %s returned %d", k.Kind(), resp.StatusCode)
	}

	var doc struct {
		Data struct {
			Data     map[string]any `json:"data"`
			Metadata struct {
				Version      int    `json:"version"`
				Destroyed    bool   `json:"destroyed"`
				DeletionTime string `json:"deletion_time"`
			} `json:"metadata"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Value{}, fmt.Errorf("envconn: bad %s response", k.Kind())
	}
	if doc.Data.Metadata.Destroyed || doc.Data.Metadata.DeletionTime != "" || doc.Data.Data == nil {
		return Value{}, ErrNotFound
	}
	raw, ok := doc.Data.Data[key]
	if !ok {
		return Value{}, ErrNotFound
	}
	s, ok := raw.(string)
	if !ok {
		b, _ := json.Marshal(raw)
		s = string(b)
	}
	return Value{Data: s, Version: strconv.Itoa(doc.Data.Metadata.Version)}, nil
}
