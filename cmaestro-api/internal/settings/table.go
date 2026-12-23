package settings

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/cactus-platform/cactus/settings"
	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"gorm.io/gorm"
)

// SQL is the Table of the platform database.
type SQL struct{ DB *sql.Client }

func (t SQL) All(ctx context.Context) ([]Row, error) {
	var out []Row
	err := t.DB.WithContext(ctx).Find(&out).Error
	return out, err
}

func (t SQL) Of(ctx context.Context, project string) ([]Row, error) {
	var out []Row
	err := t.DB.WithContext(ctx).Where("project IN ?", []string{"", project}).Find(&out).Error
	return out, err
}

func (t SQL) Save(ctx context.Context, r Row) error {
	return t.DB.WithContext(ctx).Save(&r).Error
}

func (t SQL) Delete(ctx context.Context, project string, layer settings.Layer, key string) error {
	return t.DB.WithContext(ctx).Where("project = ? AND layer = ? AND key = ?", project, layer, key).Delete(&Row{}).Error
}

func (t SQL) Replace(ctx context.Context, project string, layer settings.Layer, rows []Row) error {
	return t.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Where("project = ? AND layer = ?", project, layer).Delete(&Row{}).Error
		if err != nil || len(rows) == 0 {
			return err
		}
		return tx.Create(&rows).Error
	})
}

func (t SQL) Forget(ctx context.Context, project string) error {
	return t.DB.WithContext(ctx).Where("project = ?", project).Delete(&Row{}).Error
}

// Memory is a Table for tests.
type Memory struct {
	mu   sync.Mutex
	rows []Row
	Down bool
	// Reads counts the calls of Of.
	Reads int
}

var errDown = errors.New("settings: the database is down")

func (m *Memory) with(do func()) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Down {
		return errDown
	}
	do()
	return nil
}

func (m *Memory) remove(drop func(Row) bool) { m.rows = slices.DeleteFunc(m.rows, drop) }

func (m *Memory) All(context.Context) (out []Row, err error) {
	err = m.with(func() { out = slices.Clone(m.rows) })
	return out, err
}

func (m *Memory) Of(_ context.Context, project string) (out []Row, err error) {
	err = m.with(func() {
		m.Reads++
		for _, r := range m.rows {
			if r.Project == "" || r.Project == project {
				out = append(out, r)
			}
		}
	})
	return out, err
}

func (m *Memory) Save(_ context.Context, r Row) error {
	return m.with(func() {
		m.remove(func(o Row) bool { return o.Project == r.Project && o.Layer == r.Layer && o.Key == r.Key })
		m.rows = append(m.rows, r)
	})
}

func (m *Memory) Delete(_ context.Context, project string, layer settings.Layer, key string) error {
	return m.with(func() {
		m.remove(func(o Row) bool { return o.Project == project && o.Layer == layer && o.Key == key })
	})
}

func (m *Memory) Replace(_ context.Context, project string, layer settings.Layer, rows []Row) error {
	return m.with(func() {
		m.remove(func(o Row) bool { return o.Project == project && o.Layer == layer })
		m.rows = append(m.rows, rows...)
	})
}

func (m *Memory) Forget(_ context.Context, project string) error {
	return m.with(func() { m.remove(func(o Row) bool { return o.Project == project }) })
}
