// Package settings keeps the values of the settings that can change while Cactus
// runs. The table in Postgres is the truth; calls read a copy in the store.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/cactus-platform/cactus/settings"
	"github.com/redis/go-redis/v9"
)

// Row is one stored value.
type Row struct {
	// Project is a permanent id, empty for the whole platform.
	Project   string         `gorm:"primaryKey"`
	Layer     settings.Layer `gorm:"primaryKey"`
	Key       string         `gorm:"primaryKey"`
	Value     string
	UpdatedBy string
	UpdatedAt time.Time
}

func (Row) TableName() string { return "settings" }

// Table keeps the rows. SQL in production, memory in tests.
type Table interface {
	All(ctx context.Context) ([]Row, error)
	// Of returns the rows of the platform and of one project.
	Of(ctx context.Context, project string) ([]Row, error)
	Save(ctx context.Context, r Row) error
	Delete(ctx context.Context, project string, layer settings.Layer, key string) error
	// Replace makes rows the only ones of a layer of a project.
	Replace(ctx context.Context, project string, layer settings.Layer, rows []Row) error
	Forget(ctx context.Context, project string) error
}

// Settings reads and changes the values.
type Settings struct {
	Table Table
	// Store has the copy that calls read. Without it they read the table.
	Store *redis.Client
	Now   func() time.Time

	// changes follow one another, so that an older copy never replaces a newer one.
	mu sync.Mutex
}

const (
	// copyKey is a hash: one field per project, and platformField, which is always
	// there. Without it the store was emptied, and says nothing about projects.
	copyKey       = "settings"
	platformField = "platform"

	// repairEvery is how soon a copy that failed, or a row that someone edited by
	// hand, reaches the store.
	repairEvery = 10 * time.Second
)

// For returns what applies to a project; an empty one means the platform.
func (s *Settings) For(ctx context.Context, project string) (settings.Set, error) {
	platform, own, err := s.Rows(ctx, project)
	if err != nil {
		return settings.Set{}, err
	}
	return settings.Resolve(platform, own), nil
}

// Rows returns the stored values behind For.
func (s *Settings) Rows(ctx context.Context, project string) (platform, own settings.Rows, err error) {
	if s.Store != nil {
		if platform, own, ok := s.copied(ctx, project); ok {
			return platform, own, nil
		}
	}
	rows, err := s.Table.Of(ctx, project)
	if err != nil {
		return nil, nil, err
	}
	scopes := byProject(rows)
	return scopes[""], scopes[project], nil
}

func (s *Settings) copied(ctx context.Context, project string) (platform, own settings.Rows, ok bool) {
	found, err := s.Store.HMGet(ctx, copyKey, platformField, project).Result()
	if err != nil || len(found) != 2 {
		return nil, nil, false
	}
	text, ok := found[0].(string)
	if !ok || json.Unmarshal([]byte(text), &platform) != nil {
		return nil, nil, false
	}
	if text, ok := found[1].(string); ok && json.Unmarshal([]byte(text), &own) != nil {
		return nil, nil, false
	}
	return platform, own, true
}

func byProject(rows []Row) map[string]settings.Rows {
	out := map[string]settings.Rows{"": {}}
	for _, r := range rows {
		if out[r.Project] == nil {
			out[r.Project] = settings.Rows{}
		}
		out[r.Project].Set(r.Layer, r.Key, r.Value)
	}
	return out
}

// Load copies the whole table to the store.
func (s *Settings) Load(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(ctx)
}

func (s *Settings) load(ctx context.Context) error {
	if s.Store == nil {
		return nil
	}
	rows, err := s.Table.All(ctx)
	if err != nil {
		return err
	}
	fields := map[string]any{}
	for project, r := range byProject(rows) {
		text, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if project == "" {
			project = platformField
		}
		fields[project] = text
	}
	_, err = s.Store.TxPipelined(ctx, func(p redis.Pipeliner) error { // readers see the old copy or the new one
		p.Del(ctx, copyKey)
		p.HSet(ctx, copyKey, fields)
		return nil
	})
	return err
}

// Maintain loads the settings, and keeps the copy right until ctx ends.
func (s *Settings) Maintain(ctx context.Context) {
	if s.Store == nil {
		return
	}
	tick := time.NewTicker(repairEvery)
	defer tick.Stop()
	failing := false
	for {
		err := s.Load(ctx)
		if err != nil && !failing && ctx.Err() == nil {
			log.Printf("settings: copying them to the store: %v; calls read the database", err)
		}
		failing = err != nil
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// change writes to the table, then renews the copy. A copy that fails does not
// undo the change: the old one is dropped if possible, and Maintain repairs it.
func (s *Settings) change(ctx context.Context, write func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := write(); err != nil {
		return err
	}
	if err := s.load(ctx); err != nil {
		log.Printf("settings: the change is saved, but calls may see the old value for %s: %v", repairEvery, err)
	}
	return nil
}

func (s *Settings) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// ErrKey is about a key or a value that cannot be, safe to show.
type ErrKey struct{ Message string }

func (e *ErrKey) Error() string { return e.Message }

// Set stores a value an admin chose: for the platform, for a project, or as the
// maximum of what projects may ask for in cactus.yaml.
func (s *Settings) Set(ctx context.Context, project string, layer settings.Layer, key, value, by string) error {
	k, err := find(project, key)
	if err != nil {
		return err
	}
	if k.Platform && layer == settings.Maximum {
		return &ErrKey{key + " is about the whole platform: no project can ask for it, so it needs no maximum"}
	}
	v, err := k.Parse(value)
	if err != nil {
		return &ErrKey{err.Error()}
	}
	return s.change(ctx, func() error {
		return s.Table.Save(ctx, Row{Project: project, Layer: layer, Key: key, Value: k.Format(v), UpdatedBy: by, UpdatedAt: s.now()})
	})
}

// Reset removes a value, so that the next layer applies again.
func (s *Settings) Reset(ctx context.Context, project string, layer settings.Layer, key string) error {
	if _, err := find(project, key); err != nil {
		return err
	}
	return s.change(ctx, func() error { return s.Table.Delete(ctx, project, layer, key) })
}

func find(project, key string) (settings.Key, error) {
	k, ok := settings.Find(key)
	if !ok {
		return k, &ErrKey{"there is no setting " + key}
	}
	if k.Platform && project != "" {
		return k, &ErrKey{key + " is about the whole platform: a project cannot have its own"}
	}
	return k, nil
}

// Check compares the settings of a cactus.yaml with what the platform allows.
func (s *Settings) Check(ctx context.Context, project string, file map[string]string) (problems map[string]string, replaced []string, err error) {
	platform, own, err := s.Rows(ctx, project)
	if err != nil {
		return nil, nil, err
	}
	problems, replaced = settings.CheckFile(file, platform, own)
	return problems, replaced, nil
}

// SetFile makes the settings of a deployed cactus.yaml those of its project.
func (s *Settings) SetFile(ctx context.Context, project string, file map[string]string) error {
	if project == "" {
		return errors.New("settings: a file belongs to a project")
	}
	var rows []Row
	for key, value := range file {
		k, err := find(project, key)
		if err != nil {
			return err
		}
		v, err := k.Parse(value)
		if err != nil {
			return &ErrKey{err.Error()}
		}
		rows = append(rows, Row{Project: project, Layer: settings.File, Key: key, Value: k.Format(v), UpdatedBy: "cactus.yaml", UpdatedAt: s.now()})
	}
	return s.change(ctx, func() error { return s.Table.Replace(ctx, project, settings.File, rows) })
}

// Forget removes the settings of a deleted project.
func (s *Settings) Forget(ctx context.Context, project string) error {
	if project == "" {
		return errors.New("settings: no project")
	}
	return s.change(ctx, func() error { return s.Table.Forget(ctx, project) })
}
