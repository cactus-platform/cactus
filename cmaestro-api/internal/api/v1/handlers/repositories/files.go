package repositories

import (
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/sources"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"github.com/cactus-platform/cactus/access"
	"github.com/google/uuid"
)

// maxManifest is the size of the largest manifest.
const maxManifest = 4 << 20

// MissingFiles handles POST /{id}/missing-files: {"environment": "dev", "files": {"app.py": "<sha256>"}}.
func (h *Projects) MissingFiles(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Environment string           `json:"environment"`
		Files       sources.Manifest `json:"files"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxManifest)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "invalid_body", `Send {"files": {"app.py": "<sha256>"}}`)
		return
	}
	if err := in.Files.Check(); err != nil {
		fail(w, http.StatusBadRequest, "invalid_manifest", err.Error())
		return
	}
	// The same right as for the upload that follows.
	id, err := uuid.Parse(idParam(r))
	on := auth.ProjectResource(id)
	on.Environment = in.Environment
	if d := auth.From(r.Context()).May(access.ProjectDeploy, on); err != nil || !d.Allowed {
		fail(w, http.StatusForbidden, "forbidden", "This token cannot deploy that project")
		return
	}
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	missing, err := sources.Missing(r.Context(), h.Sources, repository.ID, in.Files)
	if err != nil {
		internal(w, "looking for files", err)
		return
	}
	response.OK(w, map[string]any{"missing": missing})
}

// complete returns the whole archive of an upload that may only have what changed.
func complete(ctx context.Context, store sources.Store, project uuid.UUID, manifest string, file io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(file)
	if err != nil || manifest == "" {
		return data, err
	}
	var m sources.Manifest
	if len(manifest) > maxManifest || json.Unmarshal([]byte(manifest), &m) != nil {
		return nil, sources.ErrInvalid
	}
	return sources.Complete(ctx, store, project, m, data, limit)
}

// refuse answers for an error of complete. It returns false for any other one.
func refuse(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, sources.ErrMissing):
		fail(w, http.StatusConflict, "files_missing", "Some files are missing: send all of them")
	case errors.Is(err, sources.ErrInvalid):
		fail(w, http.StatusBadRequest, "invalid_manifest", err.Error())
	default:
		return false
	}
	return true
}

// remember keeps the files of an upload. Without them, the next one is only larger.
func remember(ctx context.Context, store sources.Store, project uuid.UUID, archive []byte) {
	if store == nil {
		return
	}
	if err := sources.Remember(ctx, store, project, archive); err != nil {
		log.Printf("projects: %s: keeping its files: %v", project, err)
	}
}
