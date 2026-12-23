package collection

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/google/uuid"
)

type warmFakes struct {
	projects []*models.Repository
	aliases  map[uuid.UUID][]models.CatalogAlias
	warmed   []string
}

func (f *warmFakes) List(context.Context) ([]*models.Repository, error) { return f.projects, nil }
func (f *warmFakes) ListAliases(_ context.Context, p uuid.UUID) ([]models.CatalogAlias, error) {
	if a, ok := f.aliases[p]; ok {
		return a, nil
	}
	return nil, errors.New("unreadable")
}
func (f *warmFakes) KeepWarm(_ context.Context, _ crn.CRN, alias string) error {
	f.warmed = append(f.warmed, alias)
	return errors.New("one failure must not stop the others")
}

func TestWarmEnvironmentsAfterRestart(t *testing.T) {
	broken, ok := uuid.New(), uuid.New()
	f := &warmFakes{
		projects: []*models.Repository{{ID: broken}, {ID: ok}},
		aliases: map[uuid.UUID][]models.CatalogAlias{ok: {
			{Name: "prod", Kind: "env"}, {Name: "v1", Kind: "tag"}, {Name: "acme/shop/1", Kind: "preview"}, {Name: "staging", Kind: "env"},
		}},
	}
	warmEnvironments(context.Background(), f, f, f)
	if want := []string{"prod", "staging"}; !reflect.DeepEqual(f.warmed, want) {
		t.Fatalf("warmed %v, want %v", f.warmed, want)
	}
}
