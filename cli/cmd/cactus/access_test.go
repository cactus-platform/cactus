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

func TestAccessCommands(t *testing.T) {
	var sent string
	answers := map[string]any{
		"GET /api/v1/users":             []map[string]any{{"name": "ada", "email": "a@b"}, {"name": "bob", "disabled_at": "2026-01-01T00:00:00Z"}},
		"POST /api/v1/me/tokens":        map[string]any{"id": "t1", "token": "cact_secret"},
		"POST /api/v1/users/ada/tokens": map[string]any{"id": "t1", "token": "cact_secret"},
		"GET /api/v1/groups":            []map[string]any{{"name": "backend", "members": []string{"ada", "bob"}}},
		"GET /api/v1/roles":             []map[string]any{{"id": "r1", "group": "backend", "role": "viewer", "on": "shop/*/*"}},
		"POST /api/v1/roles":            map[string]any{"user": "ada", "role": "viewer", "on": "shop/*/*"},
		"GET /api/v1/limits/shop":       map[string]any{"project": "shop", "allow": []string{"x"}, "default": true},
		"PUT /api/v1/limits/shop":       map[string]any{"project": "shop", "allow": []string{}},
		"GET /api/v1/access":            map[string]any{"allowed": false, "reason": "because"},
		"GET /api/v1/settings":          []map[string]any{{"key": "a.b", "value": "3", "from": "platform", "max": "9"}},
		"PUT /api/v1/settings/a.b":      []map[string]any{{"key": "x"}, {"key": "a.b", "value": "3", "from": "project", "max": "9"}},
		"DELETE /api/v1/settings/a.b":   []map[string]any{{"key": "a.b", "value": "1", "from": "default"}},
		"GET /api/v1/me":                map[string]any{"user": "ada", "rights": []string{"viewer on shop"}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = strings.TrimSpace(r.Method + " " + strings.TrimPrefix(r.URL.String(), "/api/v1") + " " + strings.TrimSpace(string(body)))
		_ = json.NewEncoder(w).Encode(map[string]any{"data": answers[r.Method+" "+r.URL.Path]})
	}))
	defer srv.Close()

	for _, c := range []struct {
		args string
		code int
		out  string
		sent string
	}{
		{"user list", 0, "bob                      disabled", "GET /users"},
		{"user create ada --email a@b", 0, "ada created", `POST /users {"email":"a@b","name":"ada"}`},
		{"user disable ada", 0, "", `PATCH /users/ada {"disabled":true}`},
		{"user token ada --name laptop", 0, "cact_secret\n", `POST /users/ada/tokens {"expires_in":"","name":"laptop"}`},
		{"user revoke ada t1", 0, "", "DELETE /users/ada/tokens/t1"},
		{"me", 0, "ada\n  viewer on shop\n", "GET /me"},
		{"me token --name x --expires-in 1h", 0, "cact_secret\n", `POST /me/tokens {"expires_in":"1h","name":"x"}`},
		{"group list", 0, "ada, bob", "GET /groups"},
		{"group add backend ada", 0, "", "PUT /groups/backend/members/ada"},
		{"group add backend", 2, "", ""},
		{"role list", 0, "group backend", "GET /roles"},
		{"role give --user ada viewer shop", 0, "ada is viewer on shop/*/*\n", `POST /roles {"user":"ada","role":"viewer","on":"shop"}`},
		{"role give viewer shop", 2, "", ""},
		{"role remove r1", 0, "", "DELETE /roles/r1"},
		{"limit show shop", 0, "(default)", "GET /limits/shop"},
		{"limit set shop", 0, "may do nothing", `PUT /limits/shop {"allow":[]}`},
		{"limit set shop a@* b", 0, "", `PUT /limits/shop {"allow":["a@*","b"]}`},
		{"access check --user ada --as shop/prod/f project.delete shop", 0, "refused: because\n", "GET /access?action=project.delete&as=shop%2Fprod%2Ff&on=shop&user=ada"},
		{"access check", 2, "", ""},
		{"settings list", 0, "at most 9 in cactus.yaml", "GET /settings"},
		{"settings set a.b 3 --project shop", 0, "a.b is 3 (project)\n", `PUT /settings/a.b?project=shop {"value":"3"}`},
		{"settings set a.b 9 --max", 0, "to 9 at most", `PUT /settings/a.b?max=true {"value":"9"}`},
		{"settings reset a.b", 0, "a.b is 1 (default)\n", "DELETE /settings/a.b"},
		{"settings set a.b", 2, "", ""},
		{"user", 2, "", ""},
		{"user explode", 2, "", ""},
	} {
		sent = ""
		var out, errs bytes.Buffer
		a := &app{out: &out, err: &errs, stdin: strings.NewReader(""), getenv: func(string) string { return "" }}
		code := a.run(context.Background(), append([]string{"--api", srv.URL}, strings.Fields(c.args)...))
		if code != c.code || !strings.Contains(out.String(), c.out) || sent != c.sent {
			t.Errorf("%s: %d %q %q sent %q", c.args, code, out.String(), errs.String(), sent)
		}
	}
}
