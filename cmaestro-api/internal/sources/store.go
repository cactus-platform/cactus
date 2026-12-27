package sources

import (
	"context"
	"sync"
	"time"

	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
	"gorm.io/gorm/clause"
)

// File is a row of SQL.
type File struct {
	ProjectID uuid.UUID `gorm:"primaryKey"`
	Hash      string    `gorm:"primaryKey"`
	Data      []byte
	UsedAt    time.Time
}

// TableName implements gorm's Tabler.
func (File) TableName() string { return "source_files" }

// SQL is the Store of the platform database.
type SQL struct{ DB *sql.Client }

// batch keeps statements below the number of parameters that Postgres takes.
const batch = 5000

func batches(hashes []string, do func([]string) error) error {
	for len(hashes) > 0 {
		n := min(batch, len(hashes))
		if err := do(hashes[:n]); err != nil {
			return err
		}
		hashes = hashes[n:]
	}
	return nil
}

func (s SQL) Has(ctx context.Context, project uuid.UUID, hashes []string) (map[string]bool, error) {
	out := map[string]bool{}
	err := batches(hashes, func(part []string) error {
		var found []string
		err := s.DB.WithContext(ctx).Raw("UPDATE source_files SET used_at = ? WHERE project_id = ? AND hash IN ? RETURNING hash", time.Now(), project, part).Scan(&found).Error
		for _, h := range found {
			out[h] = true
		}
		return err
	})
	return out, err
}

func (s SQL) Load(ctx context.Context, project uuid.UUID, hashes []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := batches(hashes, func(part []string) error {
		var found []File
		err := s.DB.WithContext(ctx).Where("project_id = ? AND hash IN ?", project, part).Find(&found).Error
		for _, f := range found {
			out[f.Hash] = f.Data
		}
		return err
	})
	return out, err
}

func (s SQL) Save(ctx context.Context, project uuid.UUID, files map[string][]byte) error {
	now := time.Now()
	var rows []File
	for h, data := range files {
		rows = append(rows, File{ProjectID: project, Hash: h, Data: data, UsedAt: now})
	}
	db := s.DB.WithContext(ctx)
	if len(rows) > 0 {
		err := db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "project_id"}, {Name: "hash"}}, DoUpdates: clause.AssignmentColumns([]string{"used_at"}),
		}).CreateInBatches(rows, 200).Error
		if err != nil {
			return err
		}
	}
	return db.Where("project_id = ? AND used_at < ?", project, now.Add(-Keep)).Delete(&File{}).Error
}

func (s SQL) Forget(ctx context.Context, project string) error {
	return s.DB.WithContext(ctx).Where("project_id = ?", project).Delete(&File{}).Error
}

// Memory is a Store for tests. It keeps everything.
type Memory struct {
	mu    sync.Mutex
	files map[string]map[string][]byte
}

func (m *Memory) Has(ctx context.Context, project uuid.UUID, hashes []string) (map[string]bool, error) {
	found, _ := m.Load(ctx, project, hashes)
	out := map[string]bool{}
	for h := range found {
		out[h] = true
	}
	return out, nil
}

func (m *Memory) Load(_ context.Context, project uuid.UUID, hashes []string) (map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string][]byte{}
	for _, h := range hashes {
		if data, ok := m.files[project.String()][h]; ok {
			out[h] = data
		}
	}
	return out, nil
}

func (m *Memory) Save(_ context.Context, project uuid.UUID, files map[string][]byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files == nil {
		m.files = map[string]map[string][]byte{}
	}
	if m.files[project.String()] == nil {
		m.files[project.String()] = map[string][]byte{}
	}
	for h, data := range files {
		m.files[project.String()][h] = data
	}
	return nil
}

func (m *Memory) Forget(_ context.Context, project string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, project)
	return nil
}
