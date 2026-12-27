package invoke

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/cactus-platform/cactus/serve/endpoint"
)

func signed(secret, body string) endpoint.Event {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(body))
	return endpoint.Event{
		HTTP:    &endpoint.HTTPRequest{Body: []byte(body)},
		Headers: map[string]string{"x-hub-signature-256": "sha256=" + hex.EncodeToString(h.Sum(nil)), "x-github-event": "push", "x-github-delivery": "d1"},
	}
}

func TestWebhook(t *testing.T) {
	f := newFixture(queued("deploy", binding("webhook", "provider", "github", "secret", "HOOK", "path", "/gh"), binding("webhook", "provider", "github", "secret", "NONE", "path", "/other")))
	env := &fakeEnv{vars: Vars{Env: map[string]string{"HOOK": "s"}}}
	f.inv.Env = env
	if r := f.do("POST", "/deploy/gh", signed("s", `{}`)); r.Result.Status != 503 {
		t.Errorf("without a scheduler: %+v", r)
	}
	var started []Start
	f.inv.Start = func(_ context.Context, s Start) Response {
		started = append(started, s)
		return Response{Result: endpoint.Result{Status: 202}}
	}
	f.caller.User = "admin" // whatever token the request has, the Run is nobody's
	if r := f.do("POST", "/deploy/gh", signed("s", `{"ref":"main"}`)); r.Result.Status != 202 || len(started) != 1 {
		t.Fatalf("the function is private, and still takes webhooks: %+v", r)
	}
	s := started[0]
	if s.Function != "deploy" || s.Kind != "webhook" || s.Caller.User != "" || string(s.Input) != `{"delivery":"d1","event":"push","payload":{"ref":"main"}}` {
		t.Errorf("%+v %s", s, s.Input)
	}
	for name, c := range map[string]struct {
		method, path string
		ev           endpoint.Event
		status       int
	}{
		"wrong secret":     {"POST", "/deploy/gh", signed("x", `{}`), 401},
		"not signed":       {"POST", "/deploy/gh", endpoint.Event{HTTP: &endpoint.HTTPRequest{Body: []byte(`{}`)}}, 401},
		"no JSON":          {"POST", "/deploy/gh", signed("s", `a=1`), 400},
		"no such variable": {"POST", "/deploy/other", signed("", `{}`), 503},
		"another method":   {"GET", "/deploy/gh", signed("s", `{}`), 404},
	} {
		if r := f.do(c.method, c.path, c.ev); r.Result.Status != c.status {
			t.Errorf("%s: %+v", name, r.Result)
		}
	}
	if len(started) != 1 || len(f.runner.events) != 0 {
		t.Errorf("only the first one may start: %d %d", len(started), len(f.runner.events))
	}
	if env.resolve != 2 {
		t.Errorf("a request must not cost a read of the secrets: %d", env.resolve)
	}
	f.inv.hookSecrets, env.err = nil, errors.New("down")
	if r := f.do("POST", "/deploy/gh", signed("s", `{}`)); r.Result.Status != 503 {
		t.Errorf("%+v", r)
	}
	f.inv.Aliases = preview{f.inv.Aliases.(fakeAliases)}
	if r := f.do("POST", "/deploy/gh", signed("s", `{}`)); r.Result.Status != 409 {
		t.Errorf("only environments: %+v", r)
	}
}
