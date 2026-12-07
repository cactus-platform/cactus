package invoke

import (
	"strings"

	"github.com/cactus-platform/cactus/id/crn"
)

// RetireProject drops what is kept for a project that no longer exists: its idle
// instances, which still hold its environment, and the cached secret state.
// Instances serving a call finish it and age out.
func (i *Invoker) RetireProject(project crn.CRN) {
	id := project.ID.String()
	match := func(key string) bool { return strings.Contains(key, "@"+id+"/") }
	if r, ok := i.Runner.(Retirer); ok {
		r.RetireMatching(match)
	}
	i.reds.Range(func(k, _ any) bool {
		if match(k.(string)) {
			i.reds.Delete(k)
		}
		return true
	})
	i.mu.Lock()
	defer i.mu.Unlock()
	for env := range i.fps {
		if strings.HasPrefix(env, id+"/") {
			delete(i.fps, env)
		}
	}
}
