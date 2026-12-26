package stack

import (
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/people"
	"cmaestro-api/internal/stack"
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const admin = "bootstrap-secret-of-the-tests"

type nobody struct{}

func (nobody) TokenByHash(context.Context, string) (*models.APIToken, error) {
	return nil, coreRepositories.ErrTokenNotFound
}
func (nobody) TouchToken(context.Context, uuid.UUID, time.Time) error { return nil }

func TestOnlyAdministratorsReadTheStack(t *testing.T) {
	store := &people.Memory{}
	who := people.People{Store: store}
	u := people.User{ID: uuid.New(), Name: "ada"}
	_ = store.SaveUser(context.Background(), &u)
	_ = store.SaveToken(context.Background(), &people.Token{ID: uuid.New(), UserID: u.ID, Hash: auth.Hash("cact_ada")})
	r := chi.NewRouter()
	routes(r, auth.Guard{Auth: &auth.Authenticator{Tokens: nobody{}, Admin: admin, People: who}}, &stack.Stack{Checks: []stack.Check{
		{Name: "database", Probe: func(context.Context) error { return errors.New("dial 10.0.0.7:5432") }},
	}})
	for token, want := range map[string]int{admin: 200, "cact_ada": 403, "": 401} {
		req := httptest.NewRequest("GET", "/stack", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), "10.0.0.7") || want == 200 && !strings.Contains(w.Body.String(), `"state":"down"`) {
			t.Errorf("%q: %d %s", token, w.Code, w.Body)
		}
	}
}
