package envconn

import (
	"context"
	"strconv"
	"sync"
)

// Memory is an in-memory connector for tests and local development.
type Memory struct {
	mu     sync.Mutex
	values map[Ref]Value
	reads  int
}

// Set stores a value; Version is bumped on every change.
func (m *Memory) Set(ref Ref, data string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.values == nil {
		m.values = map[Ref]Value{}
	}
	ref.Version = ""
	next := 1
	if old, ok := m.values[ref]; ok {
		n, _ := strconv.Atoi(old.Version)
		next = n + 1
	}
	m.values[ref] = Value{Data: data, Version: strconv.Itoa(next)}
}

// Reads is how many Resolve calls were made.
func (m *Memory) Reads() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reads
}

func (m *Memory) Kind() string { return "memory" }

func (m *Memory) Resolve(_ context.Context, ref Ref) (Value, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads++
	ref.Version = ""
	if v, ok := m.values[ref]; ok {
		return v, nil
	}
	return Value{}, ErrNotFound
}
