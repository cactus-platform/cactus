package repositories

import (
	"bytes"
	"cmaestro-api/internal/api/transport/http/request"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	repositoriesConfig "cmaestro-api/internal/config/platform.cmaestro/repositories"
	"cmaestro-api/internal/deployments"
	"cmaestro-api/internal/ingest"
	"errors"
	"fmt"
	"log"
	"mime/multipart"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/cactus-platform/cmaestro-core/storage/dbutil"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type Handler struct {
	App *bootstrap.App
}

type createResponse struct {
	Status     models.IngestStatus `json:"status"`
	Repository *models.Repository  `json:"repository"`
	// Deployment is the id of the record to follow.
	Deployment *uuid.UUID `json:"deployment,omitempty"`
}

func NewHandler(app *bootstrap.App) *Handler {
	return &Handler{
		App: app,
	}
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	repos, err := h.App.Services.Repository.List(r.Context())

	if err != nil {
		response.Fail(w, response.ErrInternalServer)
		return
	}

	p := auth.From(r.Context())
	if p.Restricted() { // API tokens of one project never could list
		auth.Refuse(w, r, access.Decision{Reason: p.Name + " is restricted to one project"})
		return
	}
	seen := make([]*models.Repository, 0, len(repos))
	for _, repo := range repos {
		if p.May(access.ProjectList, auth.ProjectResource(repo.ID)).Allowed {
			seen = append(seen, repo)
		}
	}
	response.OK(w, seen)
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	artifactID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Fail(w, response.APIError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_repository_id",
			Message: "Invalid repository ID",
		})
		return
	}

	artifact, err := h.App.Services.Repository.Get(r.Context(), artifactID)
	if err != nil {
		if errors.Is(err, coreRepositories.ErrRepositoryNotFound) {
			response.Fail(w, response.APIError{
				Status:  http.StatusNotFound,
				Code:    "repository_not_found",
				Message: "Repository not found",
			})
			return
		}

		log.Printf("repository lookup failed: %v", err)
		response.Fail(w, response.APIError{
			Status:  http.StatusInternalServerError,
			Code:    "internal_server_error",
			Message: "Unable to retrieve repository",
		})
		return
	}

	view := struct {
		*models.Repository
		Stages []string `json:"stages,omitempty"` // in order, deployed or not
	}{Repository: artifact}
	if ingestor := h.App.Services.Ingestor; ingestor != nil && ingestor.Records != nil {
		if view.Stages, err = ingest.Stages(r.Context(), ingestor.Records, artifactID); err != nil {
			log.Printf("projects: %s: reading its stages: %v", artifactID, err) // the status matters more
		}
	}
	response.OK(w, view)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	cfg := h.App.StaticConfig.Repositories

	repository, err := loadRepositoryFromRequest(
		r,
		cfg.RepositoryNameFieldName,
		cfg.RepositoryIDFieldName,
	)
	if err != nil {
		if errors.Is(err, errMissingArtifactMetadata) {
			response.Fail(
				w,
				response.APIError{
					Status:  http.StatusBadRequest,
					Code:    "missing_artifact",
					Message: "Missing artifact metadata",
				},
			)
			return
		}

		log.Printf(
			"invalid artifact metadata: %v",
			err,
		)

		response.Fail(
			w,
			response.APIError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_artifact",
				Message: "Invalid artifact metadata",
			},
		)

		return
	}

	target, err := uploadTarget(r, cfg)
	if err != nil {
		response.Fail(w, response.APIError{Status: http.StatusBadRequest, Code: "invalid_deployment", Message: err.Error()})
		return
	}
	target.By = caller(r)

	action, on := access.ProjectDeploy, auth.ProjectResource(repository.ID)
	if repository.ID == uuid.Nil {
		action = access.ProjectCreate
	} else {
		on.Environment = target.Env // empty when cactus.yaml decides: then the right is on the project
	}
	if d := auth.From(r.Context()).May(action, on); !d.Allowed {
		log.Printf("refused to deploy: %s", d.Reason)
		response.Fail(w, response.APIError{Status: http.StatusForbidden, Code: "forbidden", Message: "This token cannot deploy that project"})
		return
	}

	isNewRepository := repository.ID == uuid.Nil
	if isNewRepository {
		repository.ID = uuid.New()
	} else {
		existingRepository, err := h.App.Services.Repository.Get(r.Context(), repository.ID)
		if err != nil {
			if errors.Is(err, coreRepositories.ErrRepositoryNotFound) {
				response.Fail(w, response.APIError{
					Status:  http.StatusNotFound,
					Code:    "repository_not_found",
					Message: "Repository not found",
				})
				return
			}

			log.Printf("repository lookup failed: %v", err)
			response.Fail(w, response.APIError{
				Status:  http.StatusInternalServerError,
				Code:    "internal_server_error",
				Message: "Unable to retrieve repository",
			})
			return
		}

		repository = existingRepository
	}

	artifact := &models.Artifact{
		ID:   uuid.New(),
		Name: repository.Name,
	}
	repository.Artifacts = []*models.Artifact{artifact}

	now := time.Now()

	if isNewRepository {
		repository.CreatedAt = now
	}
	repository.UpdatedAt = now
	artifact.CreatedAt = now
	artifact.UpdatedAt = now

	var archive []byte

	_, err = request.WithMultipartFile(
		r,
		cfg.FileFieldName,
		cfg.MaxUploadSize,
		func(
			file multipart.File,
			header *multipart.FileHeader,
		) (any, error) {

			defer file.Close()

			var err error
			archive, err = complete(r.Context(), h.App.Services.Sources, repository.ID, r.FormValue(cfg.ManifestFieldName), file, cfg.MaxUploadSize)
			if err != nil {
				return nil, err
			}
			hasher := dbutil.NewHasherReader(bytes.NewReader(archive))
			revision := uuid.NewString()

			key := fmt.Sprintf(
				"uploads/repositories/%s/%s.zip",
				repository.ID,
				revision,
			)

			object, err := h.App.Connections.ArtifactStore.UploadZip(
				r.Context(),
				hasher,
				int64(len(archive)),
				key,
			)

			if err != nil {
				return nil, fmt.Errorf(
					"upload ZIP to artifact store: %w",
					err,
				)
			}

			log.Printf(
				"uploaded %s (%d bytes)",
				object.Key,
				object.Size,
			)

			artifact.Hash = hasher.Hash()
			artifact.Revision = revision

			artifact.Path = path.Join(
				object.Bucket,
				object.Key,
			)

			artifact.Size = object.Size
			artifact.Format = "application/zip"
			artifact.Status = "uploaded"
			repository.Status = artifact.Status

			return &object, nil
		},
	)

	if refuse(w, err) {
		return
	}
	if err != nil {
		log.Printf(
			"upload failed: %v",
			err,
		)

		response.Fail(
			w,
			cfg.Errors.ErrorNameWhenUploadFails,
		)

		return
	}

	var persistErr error
	if isNewRepository {
		if persistErr = own(r.Context(), h.App.Services.People, repository.ID); persistErr == nil {
			persistErr = h.App.Services.Repository.Create(r.Context(), repository)
		}
	} else {
		persistErr = h.App.Services.Repository.CreateRevision(r.Context(), repository)
	}

	if persistErr != nil {

		log.Printf(
			"artifact persistence failed: %v",
			persistErr,
		)

		response.Fail(
			w,
			response.APIError{
				Status:  http.StatusInternalServerError,
				Code:    "internal_server_error",
				Message: persistErr.Error(),
			},
		)

		return
	}

	if err := h.App.Services.Ingest.Ingest(r.Context(), repository); err != nil {
		log.Printf(
			"artifact ingest failed: %v",
			err,
		)

		response.Fail(
			w,
			response.APIError{
				Status:  http.StatusInternalServerError,
				Code:    "internal_server_error",
				Message: err.Error(),
			},
		)

		return
	}

	remember(r.Context(), h.App.Services.Sources, repository.ID, archive)

	// The build runs in the background; clients follow it through the ingest status.
	answer := createResponse{Status: models.IngestStatusPending, Repository: repository}
	if id := h.App.Services.Ingestor.Start(repository, archive, target); id != uuid.Nil {
		answer.Deployment = &id
	}
	response.Created(w, answer)
}

var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// uploadTarget reads where an upload goes, and what the client says about its
// Git state. Nothing proves the latter: it is only shown.
func uploadTarget(r *http.Request, cfg *repositoriesConfig.Config) (ingest.Target, error) {
	t := ingest.Target{
		Source: deployments.Upload,
		Env:    strings.TrimSpace(r.FormValue(cfg.EnvironmentFieldName)),
		Commit: strings.TrimSpace(r.FormValue(cfg.CommitFieldName)),
		Ref:    strings.TrimSpace(r.FormValue(cfg.RefFieldName)),
	}
	plain := func(s string) bool {
		return len(s) <= 255 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
	}
	dirty, rebuild := r.FormValue(cfg.DirtyFieldName), r.FormValue(cfg.RebuildFieldName)
	switch {
	case t.Commit != "" && !commitID.MatchString(t.Commit):
		return t, errors.New("the commit must be a full commit id")
	case !plain(t.Ref):
		return t, errors.New("the ref is not valid")
	case !plain(t.Env):
		return t, errors.New("the environment is not valid")
	case dirty != "" && dirty != "true" && dirty != "false":
		return t, errors.New("dirty must be true or false")
	case rebuild != "" && rebuild != "true" && rebuild != "false":
		return t, errors.New("rebuild must be true or false")
	default:
		t.Dirty, t.Rebuild = dirty == "true", rebuild == "true"
	}
	return t, nil
}

var errMissingArtifactMetadata = errors.New("missing artifact metadata")

func loadRepositoryFromRequest(
	r *http.Request,
	repositoryNameFieldName string,
	repositoryIDFieldName string,

) (*models.Repository, error) {
	repository := &models.Repository{
		Name: strings.TrimSpace(r.FormValue(repositoryNameFieldName)),
	}

	if idValue := strings.TrimSpace(r.FormValue(repositoryIDFieldName)); idValue != "" {
		artifactID, err := uuid.Parse(idValue)
		if err != nil {
			return nil, fmt.Errorf("invalid repository id: %w", err)
		}

		repository.ID = artifactID
	}

	if repository.ID != uuid.Nil {
		return repository, nil
	}

	if repository.Name == "" {
		return nil, errMissingArtifactMetadata
	}

	return repository, nil
}
