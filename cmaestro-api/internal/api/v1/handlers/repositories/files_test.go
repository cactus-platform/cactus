package repositories

import (
	"archive/zip"
	"bytes"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/sources"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func TestMissingFiles(t *testing.T) {
	id := uuid.New()
	f := &fake{projects: map[uuid.UUID]*models.Repository{id: {ID: id, Name: "shop"}}}
	h := &Projects{Repositories: f, Sources: &sources.Memory{}}
	r := chi.NewRouter()
	r.With(auth.Guard{Disabled: true}.RequireScope(access.ProjectDeploy)).Post("/{id}/missing-files", h.MissingFiles)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("app.py")
	w.Write([]byte("x = 1"))
	zw.Close()
	remember(context.Background(), h.Sources, id, buf.Bytes())

	known, other := sources.Hash([]byte("x = 1")), sources.Hash([]byte("x = 2"))
	for _, c := range []struct {
		project, body string
		code          int
		answer        string
	}{
		{id.String(), `{"files":{"app.py":"` + known + `","b.py":"` + other + `"}}`, 200, `"missing":["b.py"]`},
		{id.String(), `{"files":{"app.py":"` + known + `"}}`, 200, `"missing":[]`},
		{id.String(), `{"files":{"../app.py":"` + known + `"}}`, 400, "invalid_manifest"},
		{id.String(), `{}`, 400, "invalid_manifest"},
		{id.String(), `no`, 400, "invalid_body"},
		{uuid.NewString(), `{"files":{"app.py":"` + known + `"}}`, 404, ""},
		{"x", `{"files":{"app.py":"` + known + `"}}`, 403, ""},
	} {
		if w := do(r, "POST", "/"+c.project+"/missing-files", c.body); w.Code != c.code || !strings.Contains(w.Body.String(), c.answer) {
			t.Errorf("%s: %d %s", c.body, w.Code, w.Body)
		}
	}
}

// Older clients send no manifest, and their archive is taken as it is.
func TestCompleteAnUpload(t *testing.T) {
	ctx, id, store := context.Background(), uuid.New(), &sources.Memory{}
	if got, err := complete(ctx, store, id, "", strings.NewReader("as it is"), 100); err != nil || string(got) != "as it is" {
		t.Errorf("%s %v", got, err)
	}
	for manifest, want := range map[string]int{"{": http.StatusBadRequest, `{"a":"` + sources.Hash(nil) + `"}`: http.StatusConflict} {
		var empty bytes.Buffer
		zip.NewWriter(&empty).Close()
		_, err := complete(ctx, store, id, manifest, &empty, 100)
		w := httptest.NewRecorder()
		if !refuse(w, err) || w.Code != want {
			t.Errorf("%s: %d %v", manifest, w.Code, err)
		}
	}
	if refuse(httptest.NewRecorder(), errors.New("disk full")) || refuse(httptest.NewRecorder(), nil) {
		t.Error("other errors are not about the files")
	}
}
