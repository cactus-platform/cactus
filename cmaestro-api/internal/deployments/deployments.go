// Package deployments keeps every attempt to change what an environment, a tag or
// a preview serves: what was deployed, by whom, from which commit, and how it went.
package deployments

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound means that there is no such deployment.
var ErrNotFound = errors.New("deployments: not found")

// Source is where a deployment comes from.
type Source string

const (
	Upload    Source = "upload"
	Git       Source = "git"
	Rollback  Source = "rollback"
	Promotion Source = "promotion"
)

// Status is how a deployment goes.
type Status string

const (
	Building Status = "building"
	Ready    Status = "ready"
	Failed   Status = "failed"
	// Interrupted is never stored: it is what Building means after Timeout.
	Interrupted Status = "interrupted"
)

// Timeout is how long a deployment can last. One that is still building then lost
// the API that ran it.
const Timeout = 16 * time.Minute

// Deployment is one attempt.
type Deployment struct {
	ID        uuid.UUID `gorm:"primaryKey"`
	ProjectID uuid.UUID `gorm:"uniqueIndex:deployment_number,priority:1"`
	Number    int       `gorm:"uniqueIndex:deployment_number,priority:2"` // counts from 1 in each project

	// Alias is the environment, tag or preview, empty while it is not known yet,
	// and Kind its catalog.AliasKind.
	Alias string `gorm:"index"`
	Kind  string

	Source Source
	// Ref, Commit and Dirty are what the client says for an upload.
	Ref    string
	Commit string
	Dirty  bool
	// From is the deployment whose release a rollback or a promotion serves.
	From *uuid.UUID `gorm:"column:from_id"`

	Status      Status
	Reason      string   // why it failed, for people
	Diagnostics []string `gorm:"serializer:json"`
	Output      string   // the end of what a failed build wrote

	// Changed and Unchanged are the functions of the release, compared with what the
	// alias served before. Both are empty for a rollback or a promotion.
	Changed   []string `gorm:"serializer:json"`
	Unchanged []string `gorm:"serializer:json"`

	Release string // its CRN, empty until there is one
	// Of cactus.yaml: its settings, its stages in order, and the main environment
	// of the project, which both belong to.
	Settings map[string]string `gorm:"serializer:json"`
	Stages   []string          `gorm:"serializer:json"`
	Main     string

	By         string `gorm:"column:made_by"`
	StartedAt  time.Time
	FinishedAt *time.Time
}

// TableName implements gorm's Tabler.
func (Deployment) TableName() string { return "deployments" }

// State is the status as of now.
func (d Deployment) State(now time.Time) Status {
	if d.Status == Building && now.Sub(d.StartedAt) > Timeout {
		return Interrupted
	}
	return d.Status
}

// Query selects deployments of a project. Empty fields select all.
type Query struct {
	Project    uuid.UUID
	Alias      string
	Kind       string
	Status     Status
	Release    string
	NotRelease string
	Limit      int
	Before     int // only lower numbers
}

// Store keeps the records. SQL in production, Memory in tests.
type Store interface {
	// Create stores d and gives it its number.
	Create(ctx context.Context, d *Deployment) error
	Save(ctx context.Context, d *Deployment) error
	Get(ctx context.Context, project, id uuid.UUID) (*Deployment, error)
	// Find returns the newest first, without their output.
	Find(ctx context.Context, q Query) ([]Deployment, error)
	// Forget removes those of a deleted project.
	Forget(ctx context.Context, project string) error
}

// Last returns the newest deployment that q selects.
func Last(ctx context.Context, s Store, q Query) (*Deployment, error) {
	q.Limit = 1
	found, err := s.Find(ctx, q)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNotFound
	}
	return &found[0], nil
}
