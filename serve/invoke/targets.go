package invoke

import (
	"context"
	"fmt"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

// CatalogTargets implements Versions on a catalog.Store.
type CatalogTargets struct{ Store catalog.Store }

// Targets loads every function version of a release as a route target.
func (c CatalogTargets) Targets(ctx context.Context, rel catalog.Release) ([]endpoint.Target, error) {
	out := make([]endpoint.Target, 0, len(rel.Versions))
	for _, id := range rel.Versions {
		v, err := c.Store.Version(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("release %s: version %s: %w", rel.ID, id, err)
		}
		out = append(out, endpoint.Target{Version: v.ID, Function: v.Function, Spec: v.Spec, Image: v.Image})
	}
	return out, nil
}
