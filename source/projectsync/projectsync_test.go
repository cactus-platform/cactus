package projectsync

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/source/projectconfig"
)

var secret = []byte("hook-secret")

func delivery(t *testing.T, event, body string, sig string) *http.Request {
	t.Helper()
	r := httptest.NewRequest("POST", "/hooks/github", strings.NewReader(body))
	r.Header.Set("X-GitHub-Event", event)
	r.Header.Set("X-GitHub-Delivery", "d-1")
	if sig == "" {
		sig = Sign(secret, []byte(body))
	}
	r.Header.Set("X-Hub-Signature-256", sig)
	return r
}

func TestSignatureIsRequiredAndChecked(t *testing.T) {
	body := `{"ref":"refs/heads/main","after":"abc","repository":{"full_name":"acme/shop"}}`
	for name, req := range map[string]*http.Request{
		"wrong":   delivery(t, "push", body, "sha256=00"),
		"missing": delivery(t, "push", body, "none"),
	} {
		if _, err := (GitHub{}).HandleWebhook(req, secret); !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := (GitHub{}).HandleWebhook(delivery(t, "push", body, ""), nil); !errors.Is(err, ErrBadSignature) {
		t.Errorf("an empty secret must never validate: %v", err)
	}
	tampered := delivery(t, "push", body, Sign(secret, []byte(body)))
	tampered.Body = httptest.NewRequest("POST", "/", strings.NewReader(strings.Replace(body, "main", "evil", 1))).Body
	if _, err := (GitHub{}).HandleWebhook(tampered, secret); !errors.Is(err, ErrBadSignature) {
		t.Errorf("tampered body: %v", err)
	}
}

func TestPushEvents(t *testing.T) {
	g := GitHub{}
	evs, err := g.HandleWebhook(delivery(t, "push", `{"ref":"refs/heads/main","after":"abc123","repository":{"full_name":"acme/shop"}}`, ""), secret)
	if err != nil || len(evs) != 1 {
		t.Fatal(err)
	}
	e := evs[0]
	if e.Kind != Branch || e.Name != "main" || e.SHA != "abc123" || e.Action != Updated || e.Repo != (Repo{"github", "acme", "shop"}) || e.Delivery != "d-1" {
		t.Fatalf("%+v", e)
	}
	evs, _ = g.HandleWebhook(delivery(t, "push", `{"ref":"refs/tags/v1.2.0","after":"def","repository":{"full_name":"acme/shop"}}`, ""), secret)
	if evs[0].Kind != Tag || evs[0].Name != "v1.2.0" {
		t.Fatalf("%+v", evs[0])
	}
	evs, _ = g.HandleWebhook(delivery(t, "push", `{"ref":"refs/heads/old","deleted":true,"after":"000","repository":{"full_name":"acme/shop"}}`, ""), secret)
	if evs[0].Action != Deleted {
		t.Fatalf("%+v", evs[0])
	}
	if _, err := g.HandleWebhook(delivery(t, "push", `{"ref":"refs/notes/x","repository":{"full_name":"a/b"}}`, ""), secret); !errors.Is(err, ErrIgnored) {
		t.Fatalf("other refs are ignored: %v", err)
	}
	if _, err := g.HandleWebhook(delivery(t, "ping", `{"zen":"x"}`, ""), secret); !errors.Is(err, ErrIgnored) {
		t.Fatalf("ping: %v", err)
	}
}

func pr(action string, fork, draft, merged bool) string {
	head := `"repo":{"full_name":"acme/shop"}`
	if fork {
		head = `"repo":{"full_name":"mallory/shop"}`
	}
	b := func(v bool) string {
		if v {
			return "true"
		}
		return "false"
	}
	return `{"action":"` + action + `","number":142,"repository":{"full_name":"acme/shop"},"pull_request":{"number":142,"draft":` + b(draft) + `,"merged":` + b(merged) + `,"user":{"login":"qe"},"head":{"sha":"h1",` + head + `},"base":{"ref":"main","repo":{"full_name":"acme/shop"}}}}`
}

func TestPullRequestEvents(t *testing.T) {
	g := GitHub{}
	evs, err := g.HandleWebhook(delivery(t, "pull_request", pr("synchronize", false, false, false), ""), secret)
	if err != nil {
		t.Fatal(err)
	}
	e := evs[0]
	if e.Kind != PullRequest || e.Action != Updated || e.SHA != "h1" || e.PR.Number != 142 || e.PR.Fork || e.PR.Base != "main" || e.PR.Author != "qe" {
		t.Fatalf("%+v %+v", e, e.PR)
	}
	evs, _ = g.HandleWebhook(delivery(t, "pull_request", pr("closed", false, false, true), ""), secret)
	if evs[0].Action != Deleted || !evs[0].PR.Merged {
		t.Fatalf("%+v", evs[0])
	}
	evs, _ = g.HandleWebhook(delivery(t, "pull_request", pr("opened", true, false, false), ""), secret)
	if !evs[0].PR.Fork {
		t.Fatal("a head in another repository is a fork")
	}
	nohead := strings.Replace(pr("opened", false, false, false), `"repo":{"full_name":"acme/shop"}},"base"`, `"repo":null},"base"`, 1)
	evs, _ = g.HandleWebhook(delivery(t, "pull_request", nohead, ""), secret)
	if !evs[0].PR.Fork {
		t.Fatal("a deleted head repository must count as a fork")
	}
	if _, err := g.HandleWebhook(delivery(t, "pull_request", pr("labeled", false, false, false), ""), secret); !errors.Is(err, ErrIgnored) {
		t.Fatalf("labels do not rebuild: %v", err)
	}
}

func cfg(t *testing.T, doc string) Policy {
	t.Helper()
	c, err := projectconfig.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return PolicyFrom("shop", c)
}

const policyDoc = `
version: 1
project: shop
environments:
  prod:    { branch: main }
  staging: { branch: "release/*" }
previews: { enabled: true, ttl: 48h, env_from: staging }
versions: { tags: "v*" }
`

func TestPolicyBranchesAndTags(t *testing.T) {
	p := cfg(t, policyDoc)
	repo := Repo{"github", "acme", "shop"}
	cases := []struct {
		ev   RefEvent
		kind Kind
		env  string
		ver  string
	}{
		{RefEvent{Repo: repo, Kind: Branch, Name: "main", Action: Updated}, Deploy, "prod", ""},
		{RefEvent{Repo: repo, Kind: Branch, Name: "release/1.4", Action: Updated}, Deploy, "staging", ""},
		{RefEvent{Repo: repo, Kind: Branch, Name: "main", Action: Deleted}, RetireEnv, "prod", ""},
		{RefEvent{Repo: repo, Kind: Branch, Name: "feature/x", Action: Updated}, Ignore, "", ""},
		{RefEvent{Repo: repo, Kind: Tag, Name: "v1.4.2", Action: Updated}, Release, "", "v1.4.2"},
		{RefEvent{Repo: repo, Kind: Tag, Name: "nightly", Action: Updated}, Ignore, "", ""},
		{RefEvent{Repo: repo, Kind: Tag, Name: "v1.4.2", Action: Deleted}, Ignore, "", ""},
	}
	for _, c := range cases {
		d := p.Decide(c.ev)
		if d.Kind != c.kind || d.Environment != c.env || d.Version != c.ver {
			t.Errorf("%s %s %s: %+v", c.ev.Kind, c.ev.Name, c.ev.Action, d)
		}
		if d.Kind == Ignore && d.Reason == "" {
			t.Errorf("an ignored event must say why: %+v", c.ev)
		}
	}
	if d := (Policy{}).Decide(RefEvent{Kind: Branch, Name: "main"}); d.Kind != Ignore {
		t.Fatal("no environments: nothing deploys")
	}
}

func TestPolicyPreviews(t *testing.T) {
	p := cfg(t, policyDoc)
	repo := Repo{"github", "acme", "shop"}
	ev := func(a Action, pr PR) RefEvent {
		return RefEvent{Repo: repo, Kind: PullRequest, Action: a, PR: &pr}
	}
	d := p.Decide(ev(Updated, PR{Number: 142}))
	if d.Kind != Preview || d.Preview != "acme/shop/142" || d.TTL != 48*time.Hour || d.Environment != "staging" {
		t.Fatalf("%+v", d)
	}
	if d := p.Decide(ev(Deleted, PR{Number: 142, Fork: true})); d.Kind != TeardownPreview || d.Preview != "acme/shop/142" {
		t.Fatalf("closing always tears down, even a fork's: %+v", d)
	}
	if d := p.Decide(ev(Updated, PR{Number: 7, Fork: true})); d.Kind != Ignore || !strings.Contains(d.Reason, "fork") {
		t.Fatalf("forks never deploy: %+v", d)
	}
	if d := p.Decide(ev(Updated, PR{Number: 7, Draft: true})); d.Kind != Ignore {
		t.Fatalf("drafts: %+v", d)
	}
	if d := cfg(t, "version: 1\nproject: shop\n").Decide(ev(Updated, PR{Number: 1})); d.Kind != Ignore {
		t.Fatalf("previews are off by default: %+v", d)
	}
	def := cfg(t, "version: 1\nproject: shop\npreviews: { enabled: true }\n")
	if d := def.Decide(ev(Updated, PR{Number: 1})); d.TTL != DefaultPreviewTTL || d.Environment != "staging" {
		t.Fatalf("defaults: %+v", d)
	}
	bad := cfg(t, "version: 1\nproject: shop\npreviews: { enabled: true, ttl: soon }\n")
	if d := bad.Decide(ev(Updated, PR{Number: 1})); d.Kind != Ignore {
		t.Fatalf("an invalid ttl must not deploy with a surprise default: %+v", d)
	}
	if d := p.Decide(RefEvent{Kind: PullRequest}); d.Kind != Ignore {
		t.Fatal("missing details")
	}
}

func TestRegistry(t *testing.T) {
	r := Registry{}
	r.Register(GitHub{})
	if r["github"] == nil {
		t.Fatal("register")
	}
}

func TestIdentify(t *testing.T) {
	r, err := (GitHub{}).Identify([]byte(`{"repository":{"full_name":"acme/shop"}}`))
	if err != nil || r != (Repo{"github", "acme", "shop"}) {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := (GitHub{}).Identify([]byte(`{"zen":"x"}`)); !errors.Is(err, ErrIgnored) {
		t.Fatalf("no repository: %v", err)
	}
	if _, err := (GitHub{}).Identify([]byte(`nope`)); err == nil {
		t.Fatal("garbage must fail")
	}
}

func TestPreviewIDsUseThePlatformProjectName(t *testing.T) {
	c, _ := projectconfig.Parse([]byte("version: 1\nproject: renamed-in-yaml\npreviews: { enabled: true }\n"))
	d := PolicyFrom("shop", c).Decide(RefEvent{Repo: Repo{"github", "acme", "shop"}, Kind: PullRequest, Action: Updated, PR: &PR{Number: 5}})
	if d.Preview != PreviewID("acme", "shop", 5) || d.Preview != "acme/shop/5" {
		t.Fatalf("a preview must be findable again at close time without cactus.yaml: %q", d.Preview)
	}
}
