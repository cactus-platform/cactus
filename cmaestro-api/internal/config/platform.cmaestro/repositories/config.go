package repositories

import (
	"cmaestro-api/internal/api/transport/http/response"
	"fmt"
	"net/http"
)

type Config struct {
	// Multipart field containing the uploaded artifact file
	FileFieldName string `json:"fileFieldName"`

	// Multipart field containing the repository name metadata
	RepositoryNameFieldName string `json:"repositoryNameFieldName"`

	// Multipart field containing an optional existing repository ID
	RepositoryIDFieldName string `json:"repositoryIDFieldName"`

	// Multipart fields that say, optionally, where to deploy and what the
	// uploaded directory is in Git
	EnvironmentFieldName string `json:"environmentFieldName"`
	CommitFieldName      string `json:"commitFieldName"`
	RefFieldName         string `json:"refFieldName"`
	DirtyFieldName       string `json:"dirtyFieldName"`
	RebuildFieldName     string `json:"rebuildFieldName"`

	// Multipart field with every file of the project and its hash. The archive then only
	// has those that the platform misses.
	ManifestFieldName string `json:"manifestFieldName"`

	MaxUploadSize int64 `json:"maxUploadSize"`

	Errors *Errors
}

type Errors struct {
	ErrorNameWhenUploadFails response.APIError `json:"error_name_when_upload_fails"`
	ErrorWhenUploadFails     response.APIError `json:"error_when_upload_fails"`
	ErrorWhenHashingFails    response.APIError `json:"error_when_hashing_fails"`
}

func Load() *Config {
	fileField := "platform.cactus.repository.source"
	repositoryIDField := "platform.cactus.repository.id"
	repositoryNameField := "platform.cactus.repository.name"

	return &Config{
		FileFieldName:           fileField,
		RepositoryNameFieldName: repositoryNameField,
		RepositoryIDFieldName:   repositoryIDField,
		EnvironmentFieldName:    "platform.cactus.deployment.environment",
		CommitFieldName:         "platform.cactus.deployment.commit",
		RefFieldName:            "platform.cactus.deployment.ref",
		DirtyFieldName:          "platform.cactus.deployment.dirty",
		RebuildFieldName:        "platform.cactus.deployment.rebuild",
		ManifestFieldName:       "platform.cactus.repository.manifest",
		MaxUploadSize:           10 << 20,

		Errors: &Errors{
			ErrorNameWhenUploadFails: response.APIError{
				Status: http.StatusBadRequest,
				Code:   "INVALID_SOURCE_UPLOAD",
				Message: fmt.Sprintf(
					"Invalid source code upload, field=[%s] is undefined or invalid",
					fileField,
				),
			},

			ErrorWhenUploadFails: response.APIError{
				Status:  http.StatusInternalServerError,
				Code:    "INVALID_SOURCE_UPLOAD",
				Message: "Error occurred during upload to Cactus Artifact Database",
			},

			ErrorWhenHashingFails: response.APIError{
				Status:  http.StatusInternalServerError,
				Code:    "INVALID_SOURCE_HASHING",
				Message: "Invalid source code hashing, error occurred during upload to Cactus Artifact Database",
			},
		},
	}
}
