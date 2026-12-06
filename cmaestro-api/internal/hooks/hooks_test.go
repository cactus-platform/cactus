package hooks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/projectsync"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/google/uuid"
)

type fakeBindings struct{ b *models.ProjectBinding }

func (f fakeBindings) BindingByRemote(_ context.Context, p, o, n string) (*models.ProjectBinding, error) {
	if f.b == nil || f.b.Provider != p || f.b.Owner != o || f.b.Name != n {
		return nil, coreRepositories.ErrBindingNotFound
	}
	return f.b, nil
}

type memDedup struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (m *memDedup) First(k string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen == nil {
		m.seen = map[string]bool{}
	}
	if m.seen[k] {
		return false, nil
	}
	m.seen[k] = true
	return true, nil
}
func (m *memDedup) Forget(k string) { m.mu.Lock(); delete(m.seen, k); m.mu.Unlock() }

type fixture struct {
	svc     *Service
	project uuid.UUID
	secrets *envconn.Memory
	got     []projectsync.RefEvent
	sinkErr error
}

const body = `{"ref":"refs/heads/main","after":"abcdef123456","repository":{"full_name":"acme/shop"}}`

var secret = "whsec_123456"

func newFixture() *fixture {
	f := &fixture{project: uuid.New(), secrets: &envconn.Memory{}}
	f.secrets.Set(SecretPath(f.project), secret)
	f.svc = &Service{
		Controllers: projectsync.Registry{"github": projectsync.GitHub{}},
		Bindings:    fakeBindings{&models.ProjectBinding{ID: uuid.New(), RepositoryID: f.project, Provider: "github", Owner: "acme", Name: "shop"}},
		Secrets:     envconn.Registry{envconn.DefaultConnector: f.secrets},
		Dedup:       &memDedup{},
		Sink: SinkFunc(func(_ context.Context, _ *models.ProjectBinding, ev projectsync.RefEvent) error {
			f.got = append(f.got, ev)
			return f.sinkErr
		}),
	}
	return f
}

func req(payload, event, delivery, sig string) *http.Request {
	r := httptest.NewRequest("POST", "/hooks/github", strings.NewReader(payload))
	r.Header.Set("X-GitHub-Event", event)
	r.Header.Set("X-GitHub-Delivery", delivery)
	r.Header.Set("X-Hub-Signature-256", sig)
	return r
}

func signed(payload, event, delivery string) *http.Request {
	return req(payload, event, delivery, projectsync.Sign([]byte(secret), []byte(payload)))
}

func TestAcceptsAuthenticDelivery(t *testing.T) {
	f := newFixture()
	out, err := f.svc.Receive(context.Background(), "github", signed(body, "push", "d1"))
	if err != nil || out != Accepted || len(f.got) != 1 || f.got[0].Name != "main" || f.got[0].SHA != "abcdef123456" {
		t.Fatalf("%v %v %+v", out, err, f.got)
	}
}

func TestDuplicateDeliveriesAreDropped(t *testing.T) {
	f := newFixture()
	f.svc.Receive(context.Background(), "github", signed(body, "push", "d1"))
	out, err := f.svc.Receive(context.Background(), "github", signed(body, "push", "d1"))
	if err != nil || out != Duplicate || len(f.got) != 1 {
		t.Fatalf("%v %v %d", out, err, len(f.got))
	}
}

func TestFailedHandlingAllowsTheProvidersRetry(t *testing.T) {
	f := newFixture()
	f.sinkErr = errors.New("boom")
	if _, err := f.svc.Receive(context.Background(), "github", signed(body, "push", "d1")); err == nil {
		t.Fatal("sink failure must surface")
	}
	f.sinkErr = nil
	out, err := f.svc.Receive(context.Background(), "github", signed(body, "push", "d1"))
	if err != nil || out != Accepted {
		t.Fatalf("retry: %v %v", out, err)
	}
}

func TestUnauthenticDeliveriesAreRefusedAlike(t *testing.T) {
	f := newFixture()
	ctx := context.Background()
	if _, err := f.svc.Receive(ctx, "github", req(body, "push", "d1", "sha256=00")); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("bad signature: %v", err)
	}
	other := strings.Replace(body, "acme/shop", "acme/other", 1)
	if _, err := f.svc.Receive(ctx, "github", signed(other, "push", "d2")); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unbound repository must look the same as a bad signature: %v", err)
	}
	f.svc.Secrets = envconn.Registry{envconn.DefaultConnector: &envconn.Memory{}}
	if _, err := f.svc.Receive(ctx, "github", signed(body, "push", "d3")); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("no secret configured: %v", err)
	}
	if len(f.got) != 0 {
		t.Fatal("nothing may reach the sink")
	}
}

func TestDedupHappensOnlyAfterAuthentication(t *testing.T) {
	f := newFixture()
	f.svc.Receive(context.Background(), "github", req(body, "push", "d1", "sha256=00"))
	out, err := f.svc.Receive(context.Background(), "github", signed(body, "push", "d1"))
	if err != nil || out != Accepted {
		t.Fatalf("a forged delivery must not burn the real one's id: %v %v", out, err)
	}
}

func TestOtherCases(t *testing.T) {
	f := newFixture()
	ctx := context.Background()
	if _, err := f.svc.Receive(ctx, "gitea", signed(body, "push", "d")); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("provider: %v", err)
	}
	if out, _ := f.svc.Receive(ctx, "github", signed(body, "ping", "d9")); out != Ignored {
		t.Fatalf("ping: %v", out)
	}
	if out, _ := f.svc.Receive(ctx, "github", signed(`{"zen":"x"}`, "ping", "d8")); out != Ignored {
		t.Fatalf("no repository: %v", out)
	}
	if _, err := f.svc.Receive(ctx, "github", signed(`nope`, "push", "d7")); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("garbage: %v", err)
	}
	f.svc.Secrets = envconn.Registry{}
	if _, err := f.svc.Receive(ctx, "github", signed(body, "push", "d6")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no connector: %v", err)
	}
}

type counter struct {
	n       map[string]int64
	expired map[string]time.Duration
}

func (c *counter) Increment(k string) (int64, error)      { c.n[k]++; return c.n[k], nil }
func (c *counter) Expire(k string, d time.Duration) error { c.expired[k] = d; return nil }
func (c *counter) Delete(k string) error                  { delete(c.n, k); return nil }

func TestRedisDeduper(t *testing.T) {
	c := &counter{n: map[string]int64{}, expired: map[string]time.Duration{}}
	d := RedisDeduper{c}
	if first, _ := d.First("k", time.Hour); !first || c.expired["k"] != time.Hour {
		t.Fatal("first call wins and sets the ttl")
	}
	if first, _ := d.First("k", time.Hour); first {
		t.Fatal("second call loses")
	}
	d.Forget("k")
	if first, _ := d.First("k", time.Hour); !first {
		t.Fatal("forgotten keys can be taken again")
	}
}
