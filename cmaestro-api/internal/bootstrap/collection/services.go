package collection

import (
	"cmaestro-api/internal/addresses"
	"cmaestro-api/internal/api/gateway"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/config"
	"cmaestro-api/internal/deployments"
	"cmaestro-api/internal/history"
	"cmaestro-api/internal/hooks"
	"cmaestro-api/internal/ingest"
	"cmaestro-api/internal/people"
	"cmaestro-api/internal/replies"
	"cmaestro-api/internal/runs"
	"cmaestro-api/internal/sessions"
	"cmaestro-api/internal/settings"
	"cmaestro-api/internal/sources"
	"cmaestro-api/internal/stack"
	"cmaestro-api/internal/xray"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	gofactory "github.com/cactus-platform/cactus/build/factory/golang"
	nodefactory "github.com/cactus-platform/cactus/build/factory/node"
	pyfactory "github.com/cactus-platform/cactus/build/factory/python"
	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/lookup/goanalyzer"
	"github.com/cactus-platform/cactus/build/lookup/nodeanalyzer"
	"github.com/cactus-platform/cactus/build/lookup/pyanalyzer"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cactus/source/projectsync"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	coreServices "github.com/cactus-platform/cmaestro-core/services"
	"github.com/cactus-platform/cmaestro-core/storage/sql"
)

const defaultRegistryEndpoint = "localhost:5001"

type Services struct {
	// Sources are the files of earlier uploads.
	Sources    sources.Store
	Repository coreServices.RepositoryService
	Ingest     coreServices.IngestService
	// Ingestor builds uploaded revisions in the background.
	Ingestor *ingest.Runner
	// Invoker serves function invocations through the gateway.
	Invoker *invoke.Invoker
	// Sockets are the open WebSockets.
	Sockets *gateway.Sockets
	// Logs is the bus function output flows through, read by the live-tail endpoint.
	Logs telemetry.Bus
	// Runs is queued work. It is never nil, also without a scheduler.
	Runs *runs.Service
	// Hooks receives git provider webhooks.
	Hooks *hooks.Service
	// Guard protects the API routes.
	Guard auth.Guard
	// Secrets are the env connectors, used to manage a project's secrets.
	Secrets envconn.Registry
	// Catalog retires environments.
	Catalog catalog.Catalog
	// People are the users, groups, roles and limits.
	People people.People
	// Settings are the numbers that can change while Cactus runs.
	Settings *settings.Settings
	// History keeps past calls, traces, logs and usage. Nil when none is configured.
	History *history.ClickHouse
	// Stack is the state of the services that Cactus runs on.
	Stack *stack.Stack
	// Reports keeps the X-rays of debug calls.
	Reports xray.Reports
	// ProjectID finds a project by its name or id.
	ProjectID func(ctx context.Context, name string) (string, error)
	// Addresses knows the hosts of functions.
	Addresses *addresses.Service

	close func()
}

// Close stops the function instances this API runs.
func (s *Services) Close() error {
	s.close()
	return nil
}

// openSockets prepares the store for the sessions of WebSockets. Those of an API that
// ran before are of no use: its connections are closed.
func openSockets(ctx context.Context, conns *Connections) *gateway.Sockets {
	if conns.Store == nil {
		return &gateway.Sockets{}
	}
	kept := sessions.Store{Client: conns.Store}
	if err := kept.Clear(ctx); err != nil {
		log.Printf("WARNING: old sessions may be left in the store: %v", err)
	}
	return &gateway.Sockets{Sessions: kept}
}

// warmInterval is how often warm functions are checked: how soon a crashed
// instance is replaced and a rotated secret reaches the warm ones.
const warmInterval = 30 * time.Second

// warmEnvironments starts the functions that every environment keeps warm, after
// the API itself restarted.
func warmEnvironments(ctx context.Context, projects interface {
	List(ctx context.Context) ([]*models.Repository, error)
}, aliases interface {
	ListAliases(ctx context.Context, projectID uuid.UUID) ([]models.CatalogAlias, error)
}, invoker interface {
	KeepWarm(ctx context.Context, project crn.CRN, alias string) error
}) {
	list, err := projects.List(ctx)
	if err != nil {
		log.Printf("warm: listing projects: %v", err)
		return
	}
	for _, p := range list {
		served, err := aliases.ListAliases(ctx, p.ID)
		if err != nil {
			log.Printf("warm: listing the environments of %s: %v", p.ID, err)
			continue
		}
		for _, a := range served {
			if a.Kind != string(catalog.AliasEnv) {
				continue
			}
			if err := invoker.KeepWarm(ctx, ingest.ProjectCRN(p.ID), a.Name); err != nil {
				log.Printf("warm: %s/%s: %v", p.ID, a.Name, err)
			}
		}
	}
}

func NewServices(ctx context.Context, runtimeConfig *config.RuntimeConfig, conns *Connections, repos *Repositories) (*Services, error) {
	ingestSvc := coreServices.NewIngestService(conns.KeyVal)

	registry := os.Getenv("CMAESTRO_REGISTRY_ENDPOINT")
	if registry == "" {
		registry = defaultRegistryEndpoint
	}
	log.Printf("Image registry: %s", registry)

	scheduler, err := newScheduler()
	if err != nil {
		return nil, err
	}
	who := people.People{Store: people.SQL{DB: conns.SQL}}
	numbers := &settings.Settings{Table: settings.SQL{DB: conns.SQL}, Store: conns.Store}
	pipe := pipeline.Pipeline{
		Recorder: change.Recorder{
			Blobs: ingest.Blobs{Store: conns.ArtifactStore},
			Index: ingest.Changes{Repo: repos.Change},
		},
		Discovery: discovery.Runtime{Detectors: []discovery.Detector{discovery.Go{}, discovery.Python{}, discovery.Node{}}},
		Lookup:    lookup.New(goanalyzer.Analyzer{}, pyanalyzer.Analyzer{}, nodeanalyzer.Analyzer{}),
		Factory:   factory.New(gofactory.Adapter{}, pyfactory.Adapter{BaseImage: baseImage(registry)}, nodefactory.Adapter{}),
		Builder:   imagebuild.Idempotent{Index: ingest.Builds{Repo: repos.FunctionBuild, DB: conns.SQL}, Next: imagebuild.Docker{}},
		Repository: func(project crn.CRN, _ string, function string) string {
			return ingest.ImageRepository(registry, project, function)
		},
		Logs:      log.Writer(),
		ProjectID: projectID(repos.Repository),
		Limit:     who.Limits,
		Settings:  numbers.Check,
		Scheduler: scheduler.Installed(),
	}

	places, err := newAddresses(conns, repos.Repository)
	if err != nil {
		return nil, err
	}

	passes, err := passKeys()
	if err != nil {
		return nil, err
	}

	store := ingest.CatalogStore{Repo: repos.Catalog}
	secrets := secretRegistry(repos)
	logs := &telemetry.Memory{}
	pool := &sandbox.Pool{Provider: sandbox.ProcessProvider{}}
	invoker := &invoke.Invoker{
		Aliases:  catalog.Catalog{Store: store},
		Releases: catalog.Catalog{Store: store},
		Versions: invoke.CatalogTargets{Store: store},
		Runner:   pool,
		Launch:   launcher(),
		Logs:     logs,
		Passes:   passes,
		Limit:    who.Limits,
		Env:      ingest.EnvSource{Catalog: catalog.Catalog{Store: store}, Registry: secrets},
		Settings: numbers.For,
		// CMAESTRO_ENV_REFRESH, when set, wins over the setting env.refresh.
		EnvRefresh: envRefresh(),
		// Environments that serve real users refuse debug calls.
		Restricted: ingest.RestrictedAlias,
		Record: func(r invoke.Record) {
			log.Printf("invoke %s fn=%s alias=%s start=%s status=%d err=%q took=%s",
				r.InvocationID, r.Function, r.Alias, r.Start, r.Status, r.ErrorCode, r.Duration)
		},
	}

	if conns.Store != nil {
		invoker.Cache = replies.Store{Client: conns.Store}
	}

	repositorySvc := coreServices.NewRepositoryService(repos.Repository, ingestSvc)
	ingestor := &ingest.Runner{
		Processor: pipe,
		Status:    ingestSvc,
		Catalog:   catalog.Catalog{Store: ingest.CatalogStore{Repo: repos.Catalog}},
		Secrets:   secrets,
		Live:      invoker.KeepWarm,
		Settings:  numbers.SetFile,
		Records:   deployments.SQL{DB: conns.SQL},
	}

	guard, err := newGuard(repos)
	if err != nil {
		return nil, err
	}
	if guard.Auth != nil {
		guard.Auth.Passes, guard.Auth.Functions, guard.Auth.TokenByID, guard.Auth.People = passes, invoker, tokenByID(conns.SQL), who
	}

	watch, err := newInsight(runtimeConfig.Insight, conns.Store, numbers, logs, pool, store)
	if err != nil {
		return nil, err
	}
	invoker.Observe = watch.collector.Observe

	warmCtx, stop := context.WithCancel(context.Background())
	go numbers.Maintain(warmCtx)
	go func() {
		warmEnvironments(warmCtx, repositorySvc, repos.Project, invoker)
		invoker.Maintain(warmCtx, warmInterval)
	}()

	work := &runs.Service{Scheduler: scheduler, Invoker: invoker, Environments: environments(repositorySvc, repos.Project)}
	invoker.Start = work.Start
	return &Services{
		close: func() {
			stop()
			pool.Close()
			watch.close()
		},
		Guard:      guard,
		Sources:    sources.SQL{DB: conns.SQL},
		People:     who,
		Settings:   numbers,
		History:    watch.history,
		Stack:      newStack(conns, registry, watch.history, scheduler),
		Reports:    watch.reports,
		ProjectID:  projectID(repos.Repository),
		Addresses:  places,
		Catalog:    catalog.Catalog{Store: store},
		Secrets:    secrets,
		Repository: repositorySvc,
		Ingest:     ingestSvc,
		Invoker:    invoker,
		Sockets:    openSockets(ctx, conns),
		Logs:       logs,
		Runs:       work,
		Hooks: &hooks.Service{
			Controllers: syncRegistry(),
			Bindings:    repos.Binding,
			Secrets:     secrets,
			Dedup:       hooks.RedisDeduper{Client: conns.KeyVal},
			Sink: &hooks.Syncer{
				Projects:  repositorySvc,
				Secrets:   secrets,
				Fetchers:  map[string]hooks.Fetcher{"github": projectsync.GitHubFetcher{BaseURL: os.Getenv("CMAESTRO_GITHUB_API")}},
				Runner:    ingestor,
				Retirer:   catalog.Catalog{Store: store},
				Reporters: map[string]hooks.Reporter{"github": projectsync.GitHubStatus{BaseURL: os.Getenv("CMAESTRO_GITHUB_API")}},
				PublicURL: os.Getenv("CMAESTRO_PUBLIC_URL"),
			},
		},
		Ingestor: ingestor,
	}, nil
}

// newAddresses reads where functions answer: CMAESTRO_FUNCTIONS_DOMAIN is a domain whose
// every name leads here, and CMAESTRO_PUBLIC_URL the address of Cactus itself.
func newAddresses(conns *Connections, projects interface {
	List(ctx context.Context) ([]*models.Repository, error)
}) (*addresses.Service, error) {
	wildcard, err := addresses.ParseWildcard(os.Getenv("CMAESTRO_FUNCTIONS_DOMAIN"))
	if err != nil {
		return nil, fmt.Errorf("CMAESTRO_FUNCTIONS_DOMAIN: %w", err)
	}
	if wildcard.Domain != "" {
		log.Printf("Addresses: functions answer at <project>--<environment>.%s", wildcard.Domain)
	}
	return &addresses.Service{
		Table: addresses.SQL{DB: conns.SQL}, Wildcard: wildcard, Public: os.Getenv("CMAESTRO_PUBLIC_URL"),
		Projects: func(ctx context.Context) ([]addresses.Project, error) {
			list, err := projects.List(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]addresses.Project, len(list))
			for i, p := range list {
				out[i] = addresses.Project{ID: p.ID, Name: p.Name}
			}
			return out, nil
		},
	}, nil
}

// newScheduler tells how to reach the scheduler: CMAESTRO_SCHEDULER_URL, and the
// secret that both sides share, CMAESTRO_SCHEDULER_TOKEN. Without the first there is none.
func newScheduler() (runs.Scheduler, error) {
	s := runs.Scheduler{URL: strings.TrimRight(os.Getenv("CMAESTRO_SCHEDULER_URL"), "/"), Token: os.Getenv("CMAESTRO_SCHEDULER_TOKEN")}
	if s.URL == "" {
		log.Printf("Scheduler: none (CMAESTRO_SCHEDULER_URL is not set): schedules, queues and workflows cannot be deployed")
		return s, nil
	}
	if len(s.Token) < 24 {
		return s, errors.New("set CMAESTRO_SCHEDULER_TOKEN (at least 24 characters, the same as the scheduler's)")
	}
	return s, nil
}

// environments lists what can have cron triggers.
func environments(projects interface {
	List(ctx context.Context) ([]*models.Repository, error)
}, aliases interface {
	ListAliases(ctx context.Context, projectID uuid.UUID) ([]models.CatalogAlias, error)
}) func(ctx context.Context) ([]runs.Environment, error) {
	return func(ctx context.Context) ([]runs.Environment, error) {
		list, err := projects.List(ctx)
		if err != nil {
			return nil, err
		}
		var out []runs.Environment
		for _, p := range list {
			served, err := aliases.ListAliases(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			for _, a := range served {
				if a.Kind == string(catalog.AliasEnv) {
					out = append(out, runs.Environment{Project: p.ID, Name: a.Name})
				}
			}
		}
		return out, nil
	}
}

// secretRegistry builds the env connectors. The default connector is the
// platform OpenBao (CMAESTRO_OPENBAO_ADDR, CMAESTRO_OPENBAO_TOKEN); without it
// only literal variables work and a secret reference blocks the deploy.
func secretRegistry(repos *Repositories) envconn.Registry {
	reg := envconn.Registry{}
	addr := os.Getenv("CMAESTRO_OPENBAO_ADDR")
	if addr == "" {
		log.Printf("Secrets: no OpenBao configured, secret references will fail")
		return reg
	}
	token := os.Getenv("CMAESTRO_OPENBAO_TOKEN")
	reg[envconn.DefaultConnector] = &envconn.KV2{
		Address: addr,
		Mount:   os.Getenv("CMAESTRO_OPENBAO_MOUNT"),
		Token:   func(context.Context) (string, error) { return token, nil },
	}
	log.Printf("Secrets: default connector is OpenBao at %s", addr)

	// GitHub variables of the repository a project is bound to; the token is the
	// one stored for the repository sync, in the default connector.
	store := reg[envconn.DefaultConnector]
	reg["github"] = &envconn.GitHub{
		BaseURL: os.Getenv("CMAESTRO_GITHUB_API"),
		Remote: func(ctx context.Context, project string) (string, string, error) {
			id, err := uuid.Parse(project)
			if err != nil {
				return "", "", err
			}
			b, err := repos.Binding.BindingByProject(ctx, id)
			if err != nil {
				return "", "", err
			}
			if b.Provider != "github" {
				return "", "", errors.New("not a github repository")
			}
			return b.Owner, b.Name, nil
		},
		Token: func(ctx context.Context, project string) (string, error) {
			v, err := store.Resolve(ctx, envconn.Ref{Connector: envconn.DefaultConnector, Path: project + "/sync/token", Key: "value"})
			return v.Data, err
		},
	}
	return reg
}

// projectID finds a project that settings name, or accepts its id.
func projectID(projects interface {
	List(ctx context.Context) ([]*models.Repository, error)
}) func(ctx context.Context, name string) (string, error) {
	return func(ctx context.Context, name string) (string, error) {
		list, err := projects.List(ctx)
		if err != nil {
			return "", fmt.Errorf("looking up the project %q: %w", name, err)
		}
		for _, p := range list {
			if p.Name == name || p.ID.String() == name {
				return p.ID.String(), nil
			}
		}
		return "", fmt.Errorf("%w: %q", gateway.ErrNoProject, name)
	}
}

func envRefresh() time.Duration {
	v := os.Getenv("CMAESTRO_ENV_REFRESH")
	if v == "" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		log.Printf("ignoring invalid CMAESTRO_ENV_REFRESH %q", v)
		return 0
	}
	return d
}

func syncRegistry() projectsync.Registry {
	r := projectsync.Registry{}
	r.Register(projectsync.GitHub{})
	return r
}

// newGuard builds the API guard. Authentication is required: without a
// bootstrap admin token (CMAESTRO_ADMIN_TOKEN) the API refuses to start, unless
// CMAESTRO_AUTH=disabled is set, which is meant for local development only.
func newGuard(repos *Repositories) (auth.Guard, error) {
	if os.Getenv("CMAESTRO_AUTH") == "disabled" {
		log.Printf("WARNING: authentication is DISABLED (CMAESTRO_AUTH=disabled): every caller is an administrator")
		return auth.Guard{Disabled: true}, nil
	}
	admin := os.Getenv("CMAESTRO_ADMIN_TOKEN")
	if len(admin) < 24 {
		return auth.Guard{}, errors.New("set CMAESTRO_ADMIN_TOKEN (at least 24 characters) to bootstrap API authentication, or CMAESTRO_AUTH=disabled for local development")
	}
	return auth.Guard{Auth: &auth.Authenticator{Tokens: repos.Token, Admin: admin}}, nil
}

// passKeys reads the key that signs passes. Like the admin token it is required,
// so that functions do not silently lose their identity.
func passKeys() (pass.Keys, error) {
	keys := pass.Keys{Current: []byte(os.Getenv("CMAESTRO_PASS_KEY")), Previous: []byte(os.Getenv("CMAESTRO_PASS_KEY_PREVIOUS"))}
	if len(keys.Current) == 0 && os.Getenv("CMAESTRO_AUTH") == "disabled" {
		keys.Current = make([]byte, pass.MinKey)
		_, err := rand.Read(keys.Current)
		return keys, err
	}
	if len(keys.Current) < pass.MinKey {
		return keys, fmt.Errorf("set CMAESTRO_PASS_KEY (at least %d characters, for example from: openssl rand -hex 32)", pass.MinKey)
	}
	return keys, nil
}

func tokenByID(db *sql.Client) auth.TokenByID {
	return func(ctx context.Context, id uuid.UUID) (*models.APIToken, error) {
		var t models.APIToken
		err := db.WithContext(ctx).Where("id = ?", id).Take(&t).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, coreRepositories.ErrTokenNotFound
		}
		return &t, err
	}
}

// functionsAPI is how functions reach this API (CMAESTRO_FUNCTIONS_API), and the
// docker network that leads only there (CMAESTRO_FUNCTIONS_NETWORK).
func functionsAPI() gateway.API {
	api := gateway.API{URL: strings.TrimRight(os.Getenv("CMAESTRO_FUNCTIONS_API"), "/"), Network: os.Getenv("CMAESTRO_FUNCTIONS_NETWORK")}
	if api.URL == "" {
		log.Printf("Sandbox: functions cannot reach Cactus (CMAESTRO_FUNCTIONS_API is not set)")
	}
	return api
}

// launcher picks where function instances run: CMAESTRO_SANDBOX=docker (default)
// runs them with docker on the API host, pod runs them as Kubernetes pods
// (CMAESTRO_KUBECTL_BIN, CMAESTRO_KUBE_CONTEXT, CMAESTRO_FUNCTIONS_NAMESPACE).
func launcher() func(endpoint.Target, []string) (string, sandbox.LaunchSpec) {
	switch mode := os.Getenv("CMAESTRO_SANDBOX"); mode {
	case "pod":
		log.Printf("Sandbox: functions run as pods in %q", firstEnv("CMAESTRO_FUNCTIONS_NAMESPACE", "cactus-functions"))
		return gateway.PodLauncher(sandbox.PodOptions{
			Bin:       os.Getenv("CMAESTRO_KUBECTL_BIN"),
			Context:   os.Getenv("CMAESTRO_KUBE_CONTEXT"),
			Namespace: os.Getenv("CMAESTRO_FUNCTIONS_NAMESPACE"),
		}, functionsAPI())
	case "", "docker":
		api := functionsAPI()
		if api.URL != "" && api.Network == "" {
			log.Printf("WARNING: functions with network cactus also reach the internet: without CMAESTRO_FUNCTIONS_NETWORK, docker cannot separate the two")
		}
		return gateway.DockerLauncher(os.Getenv("CMAESTRO_DOCKER_BIN"), api)
	default:
		log.Fatalf("CMAESTRO_SANDBOX must be docker or pod, got %q", mode)
		return nil
	}
}

func firstEnv(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// baseImage names the runtime base image in the platform registry, so function
// images are built from, and pulled next to, the registry they are pushed to.
func baseImage(registry string) func(runtimeID, version string) string {
	return func(_, version string) string { return registry + "/cmaestro-python:" + version }
}
