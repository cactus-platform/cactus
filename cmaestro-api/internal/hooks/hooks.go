// Package hooks receives git provider webhooks: it finds the project a delivery
// belongs to, verifies it with that project's secret, drops duplicates and hands
// normalized ref events to a Sink.
package hooks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/projectsync"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/google/uuid"
)

const (
	maxBody  = 5 << 20
	dedupTTL = 24 * time.Hour
)

// Outcome of a delivery.
type Outcome string

const (
	Accepted  Outcome = "accepted"
	Duplicate Outcome = "duplicate"
	Ignored   Outcome = "ignored"
)

// Errors the HTTP layer maps to statuses.
var (
	ErrUnknownProvider = errors.New("hooks: unknown provider")
	ErrUnauthorized    = errors.New("hooks: unauthorized") // unknown project or bad signature: never told apart
	ErrUnavailable     = errors.New("hooks: secret store unavailable")
	ErrBadRequest      = errors.New("hooks: bad delivery")
)

// Bindings finds the project bound to a remote repository.
type Bindings interface {
	BindingByRemote(ctx context.Context, provider, owner, name string) (*models.ProjectBinding, error)
}

// Deduper remembers deliveries.
type Deduper interface {
	// First reports whether key is seen for the first time; it must be atomic.
	First(key string, ttl time.Duration) (bool, error)
	Forget(key string)
}

// Sink acts on verified events.
type Sink interface {
	Handle(ctx context.Context, binding *models.ProjectBinding, ev projectsync.RefEvent) error
}

// SinkFunc adapts a function to a Sink.
type SinkFunc func(ctx context.Context, binding *models.ProjectBinding, ev projectsync.RefEvent) error

func (f SinkFunc) Handle(ctx context.Context, b *models.ProjectBinding, ev projectsync.RefEvent) error {
	return f(ctx, b, ev)
}

// LogSink records events; it is used until the git fetch can act on them.
func LogSink(ctx context.Context, b *models.ProjectBinding, ev projectsync.RefEvent) error {
	log.Printf("projectsync: project %s: %s %s %s@%s (delivery %s)", b.RepositoryID, ev.Kind, ev.Action, ev.Name, short(ev.SHA), ev.Delivery)
	return nil
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// SecretPath is where a project's webhook secret lives in the default connector.
func SecretPath(project uuid.UUID) envconn.Ref {
	return envconn.Ref{Connector: envconn.DefaultConnector, Path: project.String() + "/sync/webhook-secret", Key: "value"}
}

// Service handles deliveries.
type Service struct {
	Controllers projectsync.Registry
	Bindings    Bindings
	Secrets     envconn.Registry
	Dedup       Deduper
	Sink        Sink
}

// Receive processes one webhook request for provider.
func (s *Service) Receive(ctx context.Context, provider string, r *http.Request) (Outcome, error) {
	c, ok := s.Controllers[provider]
	if !ok {
		return "", ErrUnknownProvider
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return "", ErrBadRequest
	}

	remote, err := c.Identify(body)
	if errors.Is(err, projectsync.ErrIgnored) {
		return Ignored, nil // e.g. an installation event without a repository
	}
	if err != nil {
		return "", ErrBadRequest
	}
	binding, err := s.Bindings.BindingByRemote(ctx, remote.Provider, remote.Owner, remote.Name)
	if errors.Is(err, coreRepositories.ErrBindingNotFound) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", fmt.Errorf("hooks: binding lookup: %w", err)
	}

	secret, err := s.secret(ctx, binding.RepositoryID)
	if err != nil {
		return "", err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	events, err := c.HandleWebhook(r, secret)
	switch {
	case errors.Is(err, projectsync.ErrBadSignature):
		return "", ErrUnauthorized
	case errors.Is(err, projectsync.ErrIgnored):
		return Ignored, nil
	case err != nil:
		return "", ErrBadRequest
	}

	// Authentic from here on. Deduplicate by delivery id: providers retry.
	var key string
	if id := events[0].Delivery; id != "" {
		key = "hook:" + provider + ":" + id
		first, err := s.Dedup.First(key, dedupTTL)
		if err != nil {
			return "", fmt.Errorf("hooks: dedup: %w", err)
		}
		if !first {
			return Duplicate, nil
		}
	}
	for _, ev := range events {
		if err := s.Sink.Handle(ctx, binding, ev); err != nil {
			if key != "" {
				s.Dedup.Forget(key) // let the provider's retry run again
			}
			return "", fmt.Errorf("hooks: handling %s %s: %w", ev.Kind, ev.Name, err)
		}
	}
	return Accepted, nil
}

func (s *Service) secret(ctx context.Context, project uuid.UUID) ([]byte, error) {
	conn, err := s.Secrets.Get(envconn.DefaultConnector)
	if err != nil {
		return nil, ErrUnavailable
	}
	v, err := conn.Resolve(ctx, SecretPath(project))
	switch {
	case errors.Is(err, envconn.ErrNotFound):
		return nil, ErrUnauthorized // no secret configured: nothing can be authentic
	case err != nil:
		return nil, ErrUnavailable
	}
	return []byte(v.Data), nil
}
