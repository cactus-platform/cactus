package invoke

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/cactus-platform/cactus/settings"
)

// Warmer is implemented by runners that can keep instances alive (sandbox.Pool).
type Warmer interface {
	KeepWarm(key string, newSpec func() sandbox.LaunchSpec, n int)
}

// warmEnv is an alias whose functions are kept warm.
type warmEnv struct {
	project crn.CRN
	alias   string
	keys    map[string]bool // the pool keys currently kept
}

// KeepWarm makes the runner hold the instances that the release served by an
// alias asks for with "warm". Launching happens in the background. Call it when
// the alias starts serving a release; Maintain then follows later changes.
//
// What an earlier release or an earlier secret version kept is let go, so an
// alias never holds more than its current release asks for.
func (i *Invoker) KeepWarm(ctx context.Context, project crn.CRN, alias string) error {
	w, ok := i.Runner.(Warmer)
	if !ok {
		return nil
	}
	i.warmMu.Lock()
	defer i.warmMu.Unlock()
	id := project.ID.String() + "/" + alias

	keys := map[string]bool{}
	_, release, err := i.Aliases.Lookup(ctx, project, alias)
	switch {
	case errors.Is(err, catalog.ErrNotFound), errors.Is(err, catalog.ErrAliasExpired):
		// Nothing serves any more: keep nothing.
	case err != nil:
		return err
	default:
		table, err := i.table(ctx, release)
		if err != nil {
			return err
		}
		for _, t := range table.Targets() {
			if t.Spec.Warm <= 0 {
				continue
			}
			set, err := i.ReadSettings(ctx, project)()
			if err != nil {
				return err
			}
			key, newSpec, err := i.instance(ctx, project, alias, t, set)
			if err != nil {
				return err
			}
			// They use memory all the time: a function must not claim a whole host.
			n := min(t.Spec.Warm, set.Int(settings.PoolMaxWarm))
			if n < t.Spec.Warm && i.warm[id] == nil {
				log.Printf("warm: %s of %s asks for %d instances, keeping %d (%s)", t.Spec.Name, id, t.Spec.Warm, n, settings.PoolMaxWarm.Name)
			}
			keys[key] = true
			w.KeepWarm(key, newSpec, n)
		}
	}

	if old := i.warm[id]; old != nil {
		stale := map[string]bool{}
		for k := range old.keys {
			if !keys[k] {
				stale[k] = true
				w.KeepWarm(k, nil, 0)
			}
		}
		if r, ok := i.Runner.(Retirer); ok && len(stale) > 0 {
			r.RetireMatching(func(k string) bool { return stale[k] })
		}
	}
	if len(keys) == 0 {
		delete(i.warm, id)
		return nil
	}
	if i.warm == nil {
		i.warm = map[string]*warmEnv{}
	}
	i.warm[id] = &warmEnv{project: project, alias: alias, keys: keys}
	return nil
}

// Maintain re-applies KeepWarm to every warm alias until ctx ends. It replaces
// instances that died or failed to start, and follows rollbacks, removed
// environments and rotated secrets.
func (i *Invoker) Maintain(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			i.maintainOnce(ctx)
		}
	}
}

func (i *Invoker) maintainOnce(ctx context.Context) {
	i.warmMu.Lock()
	envs := make([]*warmEnv, 0, len(i.warm))
	for _, e := range i.warm {
		envs = append(envs, e)
	}
	i.warmMu.Unlock()
	for _, e := range envs {
		if err := i.KeepWarm(ctx, e.project, e.alias); err != nil && ctx.Err() == nil {
			log.Printf("warm %s/%s: %v", e.project.ID, e.alias, err)
		}
	}
}
