package repositories

import (
	"cmaestro-api/internal/auth"
	repositoriesConfig "cmaestro-api/internal/config/platform.cmaestro/repositories"
	"cmaestro-api/internal/deployments"
	"cmaestro-api/internal/ingest"
	"cmaestro-api/internal/people"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// oneToken is an API token with the scope deploy, which cannot read logs.
type oneToken struct{ project uuid.UUID }

func (o oneToken) TokenByHash(_ context.Context, hash string) (*models.APIToken, error) {
	if hash == auth.Hash("cact_deploy") {
		return &models.APIToken{ID: uuid.New(), Name: "ci", ProjectID: o.project, Scopes: "deploy"}, nil
	}
	return nil, coreRepositories.ErrTokenNotFound
}
func (oneToken) TouchToken(context.Context, uuid.UUID, time.Time) error { return nil }

type fakeSwitch struct {
	said string
	err  error
}

func (f *fakeSwitch) Rollback(_ context.Context, _ uuid.UUID, environment string, id uuid.UUID, by string) (*deployments.Deployment, error) {
	f.said = "rollback " + environment + " " + id.String() + " " + by
	return &deployments.Deployment{Number: 9}, f.err
}
func (f *fakeSwitch) Promote(_ context.Context, _ uuid.UUID, environment, from string, expected uuid.UUID, by string) (*deployments.Deployment, error) {
	f.said = "promote " + from + " " + environment + " " + expected.String() + " " + by
	return &deployments.Deployment{Number: 9}, f.err
}

func TestDeploymentRoutes(t *testing.T) {
	ctx := context.Background()
	f, _, _ := setup()
	shop, other := uuid.New(), uuid.New()
	f.projects[shop] = &models.Repository{ID: shop, Name: "shop"}
	f.projects[other] = &models.Repository{ID: other, Name: "other"}
	records := &deployments.Memory{}
	add := func(project uuid.UUID, alias string, at time.Time) *deployments.Deployment {
		d := &deployments.Deployment{ID: uuid.New(), ProjectID: project, Alias: alias, Kind: "env", Status: deployments.Failed, Reason: "exit status 1", Output: "secret output", Diagnostics: []string{"x"}, StartedAt: at}
		if err := records.Create(ctx, d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	prod, dev, theirs := add(shop, "prod", time.Now()), add(shop, "dev", time.Now()), add(other, "prod", time.Now())
	lost := add(shop, "prod", time.Now().Add(-time.Hour))
	lost.Status, lost.Reason = deployments.Building, ""
	records.Save(ctx, lost)

	store := &people.Memory{}
	who := people.People{Store: store}
	user := func(name, role, on string) {
		u := people.User{ID: uuid.New(), Name: name}
		_ = store.SaveUser(ctx, &u)
		_ = store.SaveToken(ctx, &people.Token{ID: uuid.New(), UserID: u.ID, Hash: auth.Hash("cact_" + name)})
		if _, err := who.Assign(ctx, u.ID, false, role, on, func(s string) (string, error) { return s, nil }); err != nil {
			t.Fatal(err)
		}
	}
	user("owner", people.RoleOwner, shop.String())
	user("devonly", people.RoleOwner, shop.String()+"/dev/*")

	sw := &fakeSwitch{}
	h := &Projects{Repositories: f, Records: f, Deployments: records, Switch: sw}
	r := chi.NewRouter()
	h.environmentRoutes(r, auth.Guard{Auth: &auth.Authenticator{Tokens: oneToken{shop}, People: who}})
	call := func(token, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/"+shop.String()+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer cact_"+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s %s as %s: %d %s, want %d", method, path, token, w.Code, w.Body, want)
		}
		return w.Body.String()
	}
	list := func(token, query string) string {
		var out struct {
			Data []struct {
				Environment, Status string
				Number              int
				Output              *string
			}
		}
		if err := json.Unmarshal([]byte(call(token, "GET", "/deployments"+query, "", 200)), &out); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range out.Data {
			if d.Output != nil {
				t.Error("the list has the output")
			}
			got = append(got, d.Environment+" "+d.Status)
		}
		return strings.Join(got, ",")
	}

	if got := list("owner", ""); got != "prod interrupted,dev failed,prod failed" {
		t.Errorf("newest first: %s", got)
	}
	if got := list("owner", "?environment=prod&limit=1&before=3"); got != "prod failed" {
		t.Errorf("the next page: %s", got)
	}
	if got := list("devonly", ""); got != "dev failed" {
		t.Errorf("only one environment may be seen: %s", got)
	}
	call("owner", "GET", "/deployments?limit=no", "", 400)

	if got := call("owner", "GET", "/deployments/"+prod.ID.String(), "", 200); !strings.Contains(got, `"output":"secret output"`) || !strings.Contains(got, "exit status 1") {
		t.Error(got)
	}
	if got := call("deploy", "GET", "/deployments/"+prod.ID.String(), "", 200); strings.Contains(got, "secret output") || !strings.Contains(got, `"output_hidden":true`) || !strings.Contains(got, "exit status 1") {
		t.Errorf("the output needs log.read: %s", got)
	}
	call("devonly", "GET", "/deployments/"+prod.ID.String(), "", 404)
	call("devonly", "GET", "/deployments/"+dev.ID.String(), "", 200)
	call("owner", "GET", "/deployments/"+theirs.ID.String(), "", 404)
	call("owner", "GET", "/deployments/nope", "", 404)

	call("owner", "POST", "/environments/prod/rollback", "", 200)
	if sw.said != "rollback prod "+uuid.Nil.String()+" owner" {
		t.Error(sw.said)
	}
	call("owner", "POST", "/environments/prod/rollback", `{"deployment":"`+prod.ID.String()+`"}`, 200)
	if !strings.Contains(sw.said, prod.ID.String()) {
		t.Error(sw.said)
	}
	call("owner", "POST", "/environments/prod/rollback", `{"deployment":"x"}`, 400)
	call("devonly", "POST", "/environments/prod/rollback", "", 403)
	call("devonly", "POST", "/environments/dev/rollback", "", 200)

	promote := `{"from":"dev","deployment":"` + dev.ID.String() + `"}`
	call("devonly", "POST", "/environments/prod/promote", promote, 403)
	call("devonly", "POST", "/environments/dev/promote", strings.Replace(promote, "dev", "prod", 1), 403)
	call("owner", "POST", "/environments/prod/promote", "{}", 400)
	call("owner", "POST", "/environments/prod/promote", promote, 200)
	if sw.said != "promote dev prod "+dev.ID.String()+" owner" {
		t.Error(sw.said)
	}
	sw.err = &ingest.Conflict{Code: "source_changed", Message: "look again"}
	if got := call("owner", "POST", "/environments/prod/promote", promote, 409); !strings.Contains(got, "source_changed") {
		t.Error(got)
	}
	sw.err = ingest.ErrNothing
	call("owner", "POST", "/environments/prod/rollback", "", 404)
}

func TestUploadTarget(t *testing.T) {
	cfg := repositoriesConfig.Load()
	commit := strings.Repeat("a1", 20)
	for _, c := range []struct {
		env, commit, ref, dirty string
		ok                      bool
	}{
		{"", "", "", "", true},
		{"dev", commit, "refs/heads/main", "true", true},
		{"", "abc", "", "", false},
		{"", strings.ToUpper(commit), "", "", false},
		{"", "", "a\nb", "", false},
		{"", "", strings.Repeat("x", 300), "", false},
		{"a\x1bb", "", "", "", false},
		{"", "", "", "maybe", false},
	} {
		form := url.Values{cfg.EnvironmentFieldName: {c.env}, cfg.CommitFieldName: {c.commit}, cfg.RefFieldName: {c.ref}, cfg.DirtyFieldName: {c.dirty}}
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		got, err := uploadTarget(r, cfg)
		if (err == nil) != c.ok || c.ok && (got.Env != c.env || got.Commit != c.commit || got.Ref != c.ref || got.Dirty != (c.dirty == "true")) {
			t.Errorf("%+v: %+v %v", c, got, err)
		}
	}
}
