package catalog

import (
	"context"
	"sync"

	"github.com/cactus-platform/cactus/id/crn"
)

// Memory is an in-memory Store, safe for concurrent use.
type Memory struct {
	mu        sync.Mutex
	functions map[crn.CRN]Function
	versions  map[crn.CRN]FunctionVersion
	releases  map[crn.CRN]Release
	aliases   map[string]Alias
}

// NewMemory returns an empty Store.
func NewMemory() *Memory {
	return &Memory{
		functions: map[crn.CRN]Function{}, versions: map[crn.CRN]FunctionVersion{},
		releases: map[crn.CRN]Release{}, aliases: map[string]Alias{},
	}
}

func aliasKey(project crn.CRN, name string) string { return project.String() + "|" + name }

func (m *Memory) FunctionByName(_ context.Context, project crn.CRN, name string) (Function, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.functions {
		if f.Project == project && f.Name == name {
			return f, nil
		}
	}
	return Function{}, ErrNotFound
}

func (m *Memory) FunctionByID(_ context.Context, project crn.CRN, id crn.UUID) (Function, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.functions {
		if f.Project == project && f.ID.ID == id {
			return f, nil
		}
	}
	return Function{}, ErrNotFound
}

func (m *Memory) SaveFunction(_ context.Context, f Function) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.functions[f.ID] = f
	return nil
}

func (m *Memory) VersionByHash(_ context.Context, function crn.CRN, hash string) (FunctionVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range m.versions {
		if v.Function == function && v.ContentHash == hash {
			return v, nil
		}
	}
	return FunctionVersion{}, ErrNotFound
}

func (m *Memory) Version(_ context.Context, id crn.CRN) (FunctionVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.versions[id]; ok {
		return v, nil
	}
	return FunctionVersion{}, ErrNotFound
}

func (m *Memory) SaveVersion(_ context.Context, v FunctionVersion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.versions[v.ID] = v
	return nil
}

func (m *Memory) SaveRelease(_ context.Context, r Release) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releases[r.ID] = r
	return nil
}

func (m *Memory) Release(_ context.Context, id crn.CRN) (Release, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.releases[id]; ok {
		return r, nil
	}
	return Release{}, ErrNotFound
}

func (m *Memory) Alias(_ context.Context, project crn.CRN, name string) (Alias, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.aliases[aliasKey(project, name)]; ok {
		return a, nil
	}
	return Alias{}, ErrNotFound
}

func (m *Memory) SaveAlias(_ context.Context, a Alias) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.aliases[aliasKey(a.Project, a.Name)] = a
	return nil
}

func (m *Memory) DeleteAlias(_ context.Context, project crn.CRN, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.aliases, aliasKey(project, name))
	return nil
}
