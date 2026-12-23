package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectCommands(t *testing.T) {
	var changes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		shop := map[string]string{"id": "p-1", "name": "my shop", "status": "ready"}
		reply := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": v}) }
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/environments"):
			reply([]map[string]any{{"name": "prod", "functions": []map[string]any{{"name": "hello", "routes": []string{"GET /hello"}}}}, {"name": "dev"}})
		case r.Method == "GET":
			reply([]any{shop, map[string]string{"id": "p-2", "name": "other", "status": "empty"}})
		default:
			changes = append(changes, strings.TrimSpace(r.Method+" "+r.URL.String()+" "+string(body)))
			reply(map[string]any{"repository": shop})
		}
	}))
	defer srv.Close()

	for _, c := range []struct {
		args, stdin string
		code        int
		out, change string
	}{
		{"project list", "", 0, "p-2  other", ""},
		{"list --project p-1", "", 0, "prod             hello                    GET /hello\ndev              (no functions)\n", ""},
		{"project create shop", "", 0, "p-1\n", `POST /api/v1/repositories/ {"name":"shop"}`},
		{"project edit other --name new", "", 0, "other renamed to new", `PATCH /api/v1/repositories/p-2 {"name":"new"}`},
		{"project edit other", "", 2, "", ""},
		{"project delete p-1", "my shop\n", 0, "my shop deleted", "DELETE /api/v1/repositories/p-1"},
		{"project delete p-1", "shop\n", 1, "", ""},
		{"project delete p-1", "", 1, "", ""},
		{"project delete p-1 --yes --force", "", 0, "deleted", "DELETE /api/v1/repositories/p-1?force=true"},
		{"project delete nothing --yes", "", 1, "", ""},
		{"project", "", 2, "", ""},
		{"project explode", "", 2, "", ""},
	} {
		changes = nil
		var out, errs bytes.Buffer
		a := &app{out: &out, err: &errs, stdin: strings.NewReader(c.stdin), getenv: func(string) string { return "" }}
		code := a.run(context.Background(), append([]string{"--api", srv.URL}, strings.Fields(c.args)...))
		if code != c.code || !strings.Contains(out.String(), c.out) || strings.Join(changes, ";") != c.change {
			t.Errorf("%s: %d %q %q %v", c.args, code, out.String(), errs.String(), changes)
		}
	}
}
