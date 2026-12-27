package ingest

import (
	"archive/zip"
	"bytes"
	"cmaestro-api/internal/deployments"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cactus/source/projectconfig"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/google/uuid"
)

const stagedConfig = `
version: 1
environments: { dev: {}, staging: {}, prod: {} }
stages: [dev, staging, prod]
settings: { call.timeout: 20s }
env:
  prod: { KEY: { secret: true } }
`

// builder reads cactus.yaml like the pipeline, and builds one function.
type builder struct {
	err   error
	block chan struct{}
}

func (b *builder) Process(ctx context.Context, _ crn.CRN, _ string, src change.Source, _ ...pipeline.Option) (pipeline.Outcome, error) {
	if b.block != nil {
		<-b.block
	}
	if b.err != nil {
		return pipeline.Outcome{}, b.err
	}
	fsys, meta, _ := src.Snapshot(ctx)
	cfg, _, err := projectconfig.Load(fsys, ".")
	return pipeline.Outcome{Config: cfg, Functions: []pipeline.Built{{Spec: lookup.Spec{Name: "f"}, ContentHash: meta.Hash}}}, err
}

type stage struct {
	*Runner
	t       *testing.T
	records *deployments.Memory
	secrets *envconn.Memory
	build   *builder
	set     []string // what the settings became
	repo    *models.Repository
}

func newStage(t *testing.T) *stage {
	s := &stage{t: t, records: &deployments.Memory{}, secrets: &envconn.Memory{}, build: &builder{}, repo: &models.Repository{ID: shopID, Name: "shop"}}
	s.Runner = &Runner{
		Processor: s.build, Status: &statusLog{}, Records: s.records,
		Catalog: catalog.Catalog{Store: CatalogStore{Repo: newMemRepo()}},
		Secrets: envconn.Registry{envconn.DefaultConnector: s.secrets},
		Settings: func(_ context.Context, _ string, file map[string]string) error {
			s.set = append(s.set, file["call.timeout"])
			return nil
		},
	}
	return s
}

func (s *stage) secret() {
	s.secrets.Set(envconn.Ref{Connector: envconn.DefaultConnector, Path: shopID.String() + "/prod/KEY", Name: "KEY"}, "v")
}

func (s *stage) deploy(config string, target Target) *deployments.Deployment {
	s.t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("cactus.yaml")
	w.Write([]byte(config))
	zw.Close()
	id := s.Start(s.repo, buf.Bytes(), target)
	if s.build.block == nil {
		s.Wait()
	}
	d, err := s.records.Get(context.Background(), shopID, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return d
}

func (s *stage) serves(name string) string {
	a, err := s.Catalog.(catalog.Catalog).Store.Alias(context.Background(), ProjectCRN(shopID), name)
	if err != nil {
		return ""
	}
	return a.Release.String()
}

func code(err error) string {
	var c *Conflict
	if errors.As(err, &c) {
		return c.Code
	}
	return fmt.Sprint(err)
}

func TestDeploymentsKeepWhyTheyFailed(t *testing.T) {
	s := newStage(t)
	d := s.deploy(stagedConfig, Target{Env: "dev", Commit: "abc", Ref: "main", Dirty: true, By: "ada"})
	if d.Status != deployments.Ready || d.Number != 1 || d.Alias != "dev" || d.Commit != "abc" || !d.Dirty || d.By != "ada" || d.Source != deployments.Upload ||
		d.Release == "" || d.Main != "prod" || len(d.Stages) != 3 || d.Settings["call.timeout"] != "20s" || d.FinishedAt == nil {
		t.Fatalf("%+v", d)
	}
	if len(s.set) != 0 {
		t.Fatal("dev changed the settings of the project")
	}
	if !slices.Equal(d.Changed, []string{"f"}) || d.Unchanged != nil {
		t.Fatalf("the first deployment: %v %v", d.Changed, d.Unchanged)
	}
	// The same content from another commit is another deployment.
	if d = s.deploy(stagedConfig, Target{Env: "dev", Commit: "def"}); d.Commit != "def" || d.Number != 2 || d.Changed != nil || !slices.Equal(d.Unchanged, []string{"f"}) {
		t.Fatalf("%+v", d)
	}

	if d = s.deploy(stagedConfig, Target{Env: "nope"}); d.Status != deployments.Failed || !strings.Contains(d.Reason, `no environment "nope"`) {
		t.Fatalf("%+v", d)
	}
	if d = s.deploy(stagedConfig, Target{}); d.Alias != "prod" || !strings.Contains(d.Reason, "KEY") || s.serves("prod") != "" {
		t.Fatalf("a missing variable: %+v", d)
	}
	for _, c := range []struct {
		err            error
		reason, output string
	}{
		{fmt.Errorf("build f: %w", &imagebuild.Error{Step: "docker build", Err: errors.New("exit status 1"), Output: "no module x\n"}), "build f: imagebuild: docker build: exit status 1", "no module x\n"},
		{fmt.Errorf("%w: dial 10.0.0.7:5432", pipeline.ErrPlatform), platformReason, ""},
		{errors.New("no runtime was found"), "no runtime was found", ""},
	} {
		s.build.err = c.err
		if d = s.deploy(stagedConfig, Target{}); d.Status != deployments.Failed || d.Reason != c.reason || d.Output != c.output {
			t.Errorf("%v: %+v", c.err, d)
		}
	}
	s.build.err = context.DeadlineExceeded
	s.Timeout = time.Nanosecond
	if d = s.deploy(stagedConfig, Target{}); d.Reason != "It took more than 1ns" || d.Status != deployments.Failed {
		t.Fatalf("a timeout is still written down: %+v", d)
	}
	s.Reject(shopID, Target{Source: deployments.Git, Commit: "bad"}, "cactus.yaml: broken", []string{"cactus.yaml: broken"})
	if last, _ := deployments.Last(context.Background(), s.records, deployments.Query{Project: shopID}); last.Commit != "bad" || last.Reason != "cactus.yaml: broken" || last.Alias != "" {
		t.Fatalf("%+v", last)
	}
}

func TestRollback(t *testing.T) {
	ctx := context.Background()
	s := newStage(t)
	s.secret()
	old := strings.Replace(stagedConfig, "20s", "10s", 1)
	first := s.deploy(old, Target{Commit: "one"})
	if _, err := s.Rollback(ctx, shopID, "prod", uuid.Nil, "ada"); code(err) != "nothing_to_roll_back_to" {
		t.Fatal(err)
	}
	second := s.deploy(stagedConfig, Target{Commit: "two"})
	dev := s.deploy(stagedConfig, Target{Env: "dev"})

	d, err := s.Rollback(ctx, shopID, "prod", uuid.Nil, "ada")
	if err != nil || s.serves("prod") != first.Release || d.Commit != "one" || d.Source != deployments.Rollback || d.From == nil || *d.From != first.ID || d.By != "ada" || d.Status != deployments.Ready {
		t.Fatalf("%v %+v", err, d)
	}
	if got := strings.Join(s.set, ","); got != "10s,20s,10s" {
		t.Fatalf("the settings go back too: %s", got)
	}
	if _, err = s.Rollback(ctx, shopID, "prod", uuid.Nil, "ada"); err != nil || s.serves("prod") != second.Release {
		t.Fatalf("a rollback can be rolled back: %v", err)
	}
	if _, err = s.Rollback(ctx, shopID, "prod", first.ID, "ada"); err != nil || s.serves("prod") != first.Release {
		t.Fatalf("to a given one: %v", err)
	}

	s.deploy(stagedConfig, Target{Alias: "v1", Kind: catalog.AliasTag, Env: "prod"})
	s.deploy(stagedConfig, Target{Alias: "a/b/1", Kind: catalog.AliasPreview, Env: "prod", TTL: time.Hour})
	failed := s.deploy(stagedConfig, Target{Env: "nope"})
	for _, c := range []struct {
		name, env string
		id        uuid.UUID
		want      string
	}{
		{"a tag", "v1", uuid.Nil, "not_an_environment"},
		{"a preview", "a/b/1", uuid.Nil, "not_an_environment"},
		{"no environment", "nope", uuid.Nil, ErrNothing.Error()},
		{"a deployment of another environment", "prod", dev.ID, "other_environment"},
		{"a failed one", "nope", failed.ID, ErrNothing.Error()},
		{"one that does not exist, or of another project", "prod", uuid.New(), ErrNothing.Error()},
		{"the live one", "prod", first.ID, "already_live"},
	} {
		if _, err := s.Rollback(ctx, shopID, c.env, c.id, ""); code(err) != c.want {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	s.secrets.Delete(ctx, envconn.Ref{Connector: envconn.DefaultConnector, Path: shopID.String() + "/prod/KEY", Name: "KEY"})
	d, err = s.Rollback(ctx, shopID, "prod", second.ID, "")
	if code(err) != "variables_missing" || s.serves("prod") != first.Release || d.Status != deployments.Failed {
		t.Fatalf("a variable that is gone: %v %+v", err, d)
	}

	s.secret()
	s.build.block = make(chan struct{})
	s.deploy(stagedConfig, Target{})
	if _, err = s.Rollback(ctx, shopID, "prod", second.ID, ""); code(err) != "deployment_in_progress" {
		t.Fatalf("one is running: %v", err)
	}
	close(s.build.block)
	s.Wait()
}

func TestPromotion(t *testing.T) {
	ctx := context.Background()
	s := newStage(t)
	dev := s.deploy(stagedConfig, Target{Env: "dev", Commit: "one"})
	// prod was never deployed: the stages come from dev.
	d, err := s.Promote(ctx, shopID, "staging", "dev", dev.ID, "ada")
	if err != nil || d.Source != deployments.Promotion || d.Commit != "one" || s.serves("staging") != dev.Release {
		t.Fatalf("%v %+v", err, d)
	}
	for _, c := range []struct{ name, from, to, want string }{
		{"it skips one", "dev", "prod", "not_the_next_stage"},
		{"backwards", "staging", "dev", "not_the_next_stage"},
		{"after the last", "prod", "", "not_the_next_stage"},
		{"again", "dev", "staging", "already_live"},
	} {
		if _, err := s.Promote(ctx, shopID, c.to, c.from, dev.ID, ""); code(err) != c.want {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if _, err := s.Promote(ctx, shopID, "prod", "staging", dev.ID, ""); code(err) != "source_changed" {
		t.Fatalf("staging serves the promotion, not the one of dev: %v", err)
	}
	if _, err := s.Promote(ctx, shopID, "prod", "staging", d.ID, ""); code(err) != "variables_missing" || s.serves("prod") != "" {
		t.Fatalf("prod needs KEY: %v", err)
	}
	s.secret()
	if _, err := s.Promote(ctx, shopID, "prod", "staging", d.ID, ""); err != nil || s.serves("prod") != dev.Release || strings.Join(s.set, ",") != "20s" {
		t.Fatalf("%v %v", err, s.set)
	}

	// From now on, only prod changes the stages.
	s.deploy(strings.Replace(stagedConfig, "[dev, staging, prod]", "[dev, prod]", 1), Target{Env: "dev"})
	if order, err := Stages(ctx, s.records, shopID); err != nil || len(order) != 3 {
		t.Fatalf("dev changed the stages: %v %v", order, err)
	}
	s.deploy(strings.Replace(stagedConfig, "stages: [dev, staging, prod]", "", 1), Target{})
	if _, err := s.Promote(ctx, shopID, "staging", "dev", dev.ID, ""); code(err) != "no_stages" {
		t.Fatal(err)
	}
}
