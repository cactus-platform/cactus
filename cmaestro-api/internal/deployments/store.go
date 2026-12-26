package deployments

import (
	"context"
	"slices"
	"sync"

	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// SQL is the Store of the platform database.
type SQL struct{ DB *sql.Client }

func (s SQL) Create(ctx context.Context, d *Deployment) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Numbers of a project follow one another, whichever replica counts.
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "deployments "+d.ProjectID.String()).Error; err != nil {
			return err
		}
		if err := tx.Model(&Deployment{}).Where("project_id = ?", d.ProjectID).Select("COALESCE(MAX(number), 0) + 1").Scan(&d.Number).Error; err != nil {
			return err
		}
		return tx.Create(d).Error
	})
}

func (s SQL) Save(ctx context.Context, d *Deployment) error {
	// Not gorm's Save, which would create it again after its project was deleted.
	return s.DB.WithContext(ctx).Model(&Deployment{}).Where("id = ?", d.ID).Select("*").Omit("id", "number", "project_id").Updates(d).Error
}

func (s SQL) Get(ctx context.Context, project, id uuid.UUID) (*Deployment, error) {
	var found []Deployment
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", project, id).Limit(1).Find(&found).Error; err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNotFound
	}
	return &found[0], nil
}

func (s SQL) Find(ctx context.Context, q Query) ([]Deployment, error) {
	db := s.DB.WithContext(ctx).Omit("output").Where("project_id = ?", q.Project).Order("number DESC")
	for column, v := range map[string]string{"alias": q.Alias, "kind": q.Kind, "status": string(q.Status), "release": q.Release} {
		if v != "" {
			db = db.Where(column+" = ?", v)
		}
	}
	if q.NotRelease != "" {
		db = db.Where("release <> ?", q.NotRelease)
	}
	if q.Before > 0 {
		db = db.Where("number < ?", q.Before)
	}
	if q.Limit > 0 {
		db = db.Limit(q.Limit)
	}
	out := []Deployment{}
	err := db.Find(&out).Error
	return out, err
}

func (s SQL) Forget(ctx context.Context, project string) error {
	return s.DB.WithContext(ctx).Where("project_id = ?", project).Delete(&Deployment{}).Error
}

// Memory is a Store for tests.
type Memory struct {
	mu   sync.Mutex
	rows []Deployment
}

func (m *Memory) Create(_ context.Context, d *Deployment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.Number = 1
	for _, r := range m.rows {
		if r.ProjectID == d.ProjectID {
			d.Number = max(d.Number, r.Number+1)
		}
	}
	m.rows = append(m.rows, *d)
	return nil
}

func (m *Memory) Save(_ context.Context, d *Deployment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		if m.rows[i].ID == d.ID {
			m.rows[i] = *d
		}
	}
	return nil
}

func (m *Memory) Get(_ context.Context, project, id uuid.UUID) (*Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.ID == id && r.ProjectID == project {
			return &r, nil
		}
	}
	return nil, ErrNotFound
}

func (m *Memory) Find(_ context.Context, q Query) ([]Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Deployment{}
	for _, r := range slices.Backward(m.rows) {
		is := func(want, have string) bool { return want == "" || want == have }
		if r.ProjectID != q.Project || !is(q.Alias, r.Alias) || !is(q.Kind, r.Kind) || !is(string(q.Status), string(r.Status)) || !is(q.Release, r.Release) ||
			q.NotRelease != "" && q.NotRelease == r.Release || q.Before > 0 && r.Number >= q.Before || q.Limit > 0 && len(out) == q.Limit {
			continue
		}
		r.Output = ""
		out = append(out, r)
	}
	return out, nil
}

func (m *Memory) Forget(_ context.Context, project string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = slices.DeleteFunc(m.rows, func(r Deployment) bool { return r.ProjectID.String() == project })
	return nil
}
