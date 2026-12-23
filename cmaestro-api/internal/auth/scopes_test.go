package auth

import (
	"context"
	"testing"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/google/uuid"
)

// What each token could do before permissions became fine-grained, on the routes
// that existed then. A token that is already in use must not gain or lose any.
func TestTokensKeepTheirRights(t *testing.T) {
	deploy := []access.Action{
		access.ProjectGet, access.ProjectUpdate, access.ProjectDeploy, access.EnvironmentList, access.EnvironmentRetire,
		access.BindingGet, access.BindingSet, access.VariableList, access.VariableSet, access.VariableDelete,
	}
	logs := []access.Action{access.LogRead}
	admin := append(append([]access.Action{access.ProjectDelete}, deploy...), logs...)
	platformWide := map[string][]access.Action{ // the routes about no project in particular
		"deploy": {access.ProjectList, access.ProjectCreate},
		"logs":   {access.LogRead},
		"admin":  {access.ProjectList, access.ProjectCreate, access.LogRead, access.PlatformAdmin},
	}
	all := append([]access.Action{access.ProjectList, access.ProjectCreate, access.PlatformAdmin}, admin...)

	s := &store{by: map[string]*models.APIToken{}}
	a := &Authenticator{Tokens: s}
	mine, other := uuid.New(), uuid.New()
	has := func(list []access.Action, a access.Action) bool {
		for _, x := range list {
			if x == a {
				return true
			}
		}
		return false
	}
	for scope, allowed := range map[string][]access.Action{"deploy": deploy, "logs": logs, "admin": admin} {
		wide, err := a.Authenticate(context.Background(), s.add(models.APIToken{Scopes: scope}))
		if err != nil {
			t.Fatal(err)
		}
		restricted, err := a.Authenticate(context.Background(), s.add(models.APIToken{Scopes: scope, ProjectID: mine}))
		if err != nil {
			t.Fatal(err)
		}
		for _, action := range all {
			if action != access.ProjectList && action != access.ProjectCreate && action != access.PlatformAdmin {
				for id, want := range map[uuid.UUID]bool{mine: true, other: false} {
					if got := restricted.May(action, ProjectResource(id)).Allowed; got != (want && has(allowed, action)) {
						t.Errorf("restricted %s token, %s on its project %v: %v", scope, action, want, got)
					}
					if got := wide.May(action, ProjectResource(id)).Allowed; got != has(allowed, action) {
						t.Errorf("%s token, %s: %v", scope, action, got)
					}
				}
			}
			if restricted.May(action, access.Resource{}).Allowed {
				t.Errorf("restricted %s token may do %s on the whole platform", scope, action)
			}
			if got := wide.May(action, access.Resource{}).Allowed; got != (has(platformWide[scope], action) || has(allowed, action)) {
				t.Errorf("%s token, %s on the platform: %v", scope, action, got)
			}
		}
	}
}

func TestNobodyMayDoAnything(t *testing.T) {
	var p *Principal
	if p.Has(access.ProjectList) || p.May(access.ProjectList, access.Resource{}).Allowed {
		t.Error("a missing caller was allowed")
	}
}
