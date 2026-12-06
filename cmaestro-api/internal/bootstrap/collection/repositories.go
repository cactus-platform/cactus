package collection

import (
	"cmaestro-api/internal/config"
	"context"

	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
)

type Repositories struct {
	Repository    coreRepositories.RepositoryRepository
	Change        coreRepositories.ChangeRepository
	FunctionBuild coreRepositories.FunctionBuildRepository
	Catalog       coreRepositories.CatalogRepository
	Binding       coreRepositories.BindingRepository
	Token         coreRepositories.TokenRepository
}

func NewRepositories(ctx context.Context, runtimeConfig *config.RuntimeConfig, conns *Connections) (*Repositories, error) {
	return &Repositories{
		Repository:    coreRepositories.NewRepositoryRepository(conns.SQL),
		Change:        coreRepositories.NewChangeRepository(conns.SQL),
		FunctionBuild: coreRepositories.NewFunctionBuildRepository(conns.SQL),
		Catalog:       coreRepositories.NewCatalogRepository(conns.SQL),
		Binding:       coreRepositories.NewBindingRepository(conns.SQL),
		Token:         coreRepositories.NewTokenRepository(conns.SQL),
	}, nil
}
