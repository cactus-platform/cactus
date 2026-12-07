package envconn

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Purger is implemented by managers that can remove a whole subtree, which a
// project deletion needs: List only reports the values directly below a prefix.
type Purger interface {
	// Purge removes every value below prefix and returns how many were removed.
	Purge(ctx context.Context, prefix string) (int, error)
}

var errEmptyPrefix = fmt.Errorf("envconn: refusing to purge the whole secret store")

// Purge implements Purger.
func (k *KV2) Purge(ctx context.Context, prefix string) (int, error) {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return 0, errEmptyPrefix
	}
	code, body, err := k.call(ctx, http.MethodGet, "metadata/"+prefix+"?list=true", nil)
	if err != nil {
		return 0, err
	}
	if code == http.StatusNotFound {
		return 0, nil
	}
	if err := k.status(code); err != nil {
		return 0, err
	}
	var doc struct {
		Data struct {
			Keys []string `json:"keys"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return 0, fmt.Errorf("envconn: bad %s response", k.Kind())
	}
	removed := 0
	for _, key := range doc.Data.Keys {
		path := prefix + "/" + strings.TrimSuffix(key, "/")
		if strings.HasSuffix(key, "/") {
			n, err := k.Purge(ctx, path)
			removed += n
			if err != nil {
				return removed, err
			}
			continue
		}
		if err := k.Delete(ctx, Ref{Path: path}); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// Purge implements Purger.
func (m *Memory) Purge(_ context.Context, prefix string) (int, error) {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return 0, errEmptyPrefix
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for ref := range m.values {
		if strings.HasPrefix(ref.Path, prefix+"/") {
			delete(m.values, ref)
			removed++
		}
	}
	return removed, nil
}
