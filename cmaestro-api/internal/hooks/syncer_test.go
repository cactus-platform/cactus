package hooks

import (
	"archive/zip"
	"bytes"
	"cmaestro-api/internal/ingest"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cactus/source/projectsync"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/google/uuid"
)

const yamlDoc = `version: 1
project: shop
environments:
  prod:    { branch: main }
  staging: { branch: develop }
previews: { enabled: true, ttl: 24h, env_from: staging }
versions: { tags: "v*" }
`

func archive(files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range files {
		w, _ := zw.Create("acme-shop-abc/" + n)
		w.Write([]byte(c))
	}
	zw.Close()
	return buf.Bytes()
}

type fakeFetcher struct {
	data  []byte
	err   error
	token string
	sha   string
}

func (f *fakeFetcher) Fetch(_ context.Context, _ projectsync.Repo, sha, token string) (io.ReadCloser, error) {
	f.token, f.sha = token, sha
	if f.err != nil {
		return nil, f.err
	}
	return io.NopCloser(bytes.NewReader(f.data)), nil
}

type started struct {
	n      int
	repo   *models.Repository
	src    change.Source
	target ingest.Target
	reject string
}

func (s *started) StartSource(r *models.Repository, src change.Source, _ error, t ingest.Target) uuid.UUID {
	s.n++
	s.repo, s.src, s.target = r, src, t
	return uuid.Nil
}

func (s *started) Reject(_ uuid.UUID, t ingest.Target, reason string, _ []string) {
	s.target, s.reject = t, reason
}

type project struct{ r *models.Repository }

func (p project) Get(context.Context, uuid.UUID) (*models.Repository, error) { return p.r, nil }

func setup(files map[string]string) (*Syncer, *fakeFetcher, *started, *models.ProjectBinding, *envconn.Memory) {
	repo := &models.Repository{ID: uuid.New(), Name: "shop"}
	mem := &envconn.Memory{}
	f := &fakeFetcher{data: archive(files)}
	st := &started{}
	return &Syncer{
		Projects: project{repo}, Secrets: envconn.Registry{envconn.DefaultConnector: mem},
		Fetchers: map[string]Fetcher{"github": f}, Runner: st,
	}, f, st, &models.ProjectBinding{RepositoryID: repo.ID}, mem
}

var repoRef = projectsync.Repo{Provider: "github", Owner: "acme", Name: "shop"}

func TestBranchPushDeploysTheMappedEnvironment(t *testing.T) {
	s, f, st, b, mem := setup(map[string]string{"cactus.yaml": yamlDoc, "app.py": "x=1"})
	mem.Set(TokenPath(b.RepositoryID), "ghp_token")
	err := s.Handle(context.Background(), b, projectsync.RefEvent{Repo: repoRef, Kind: projectsync.Branch, Name: "develop", SHA: "abc", Action: projectsync.Updated})
	if err != nil || st.n != 1 || st.target.Env != "staging" || st.target.Alias != "" {
		t.Fatalf("%v %+v", err, st)
	}
	if f.token != "ghp_token" || f.sha != "abc" {
		t.Fatalf("fetch: %+v", f)
	}
	_, meta, _ := st.src.Snapshot(context.Background())
	if meta.Kind != change.KindGit || meta.Ref != "refs/heads/develop" || meta.SHA != "abc" {
		t.Fatalf("%+v", meta)
	}
}

func TestTagsAndPreviewsGetTheirAliasKinds(t *testing.T) {
	s, _, st, b, _ := setup(map[string]string{"cactus.yaml": yamlDoc})
	ctx := context.Background()
	s.Handle(ctx, b, projectsync.RefEvent{Repo: repoRef, Kind: projectsync.Tag, Name: "v1.4.2", SHA: "abc", Action: projectsync.Updated})
	if st.target.Alias != "v1.4.2" || st.target.Kind != catalog.AliasTag || st.target.Env != "prod" {
		t.Fatalf("tag: %+v", st.target)
	}
	s.Handle(ctx, b, projectsync.RefEvent{Repo: repoRef, Kind: projectsync.PullRequest, SHA: "def", Action: projectsync.Updated, PR: &projectsync.PR{Number: 142}})
	if st.target.Alias != "acme/shop/142" || st.target.Kind != catalog.AliasPreview || st.target.TTL.Hours() != 24 || st.target.Env != "staging" {
		t.Fatalf("preview: %+v", st.target)
	}
}

func TestEventsThatMustNotBuild(t *testing.T) {
	s, f, st, b, _ := setup(map[string]string{"cactus.yaml": yamlDoc})
	ctx := context.Background()
	for name, ev := range map[string]projectsync.RefEvent{
		"unmapped branch": {Repo: repoRef, Kind: projectsync.Branch, Name: "feature/x", SHA: "a", Action: projectsync.Updated},
		"fork pr":         {Repo: repoRef, Kind: projectsync.PullRequest, SHA: "a", Action: projectsync.Updated, PR: &projectsync.PR{Number: 1, Fork: true}},
		"other tag":       {Repo: repoRef, Kind: projectsync.Tag, Name: "nightly", SHA: "a", Action: projectsync.Updated},
	} {
		if err := s.Handle(ctx, b, ev); err != nil || st.n != 0 {
			t.Fatalf("%s: %v built=%d", name, err, st.n)
		}
	}
	f.sha = ""
	s.Handle(ctx, b, projectsync.RefEvent{Repo: repoRef, Kind: projectsync.Branch, Name: "main", Action: projectsync.Deleted})
	if f.sha != "" || st.n != 0 {
		t.Fatal("deletions must not fetch or build")
	}
}

func TestFailuresAreRetriedOnlyWhenRetryCanHelp(t *testing.T) {
	ctx := context.Background()
	ev := projectsync.RefEvent{Repo: repoRef, Kind: projectsync.Branch, Name: "main", SHA: "abc", Action: projectsync.Updated}

	s, f, st, b, _ := setup(map[string]string{"cactus.yaml": yamlDoc})
	f.err = errors.New("github down")
	if err := s.Handle(ctx, b, ev); err == nil || st.n != 0 {
		t.Fatalf("a fetch failure must surface so the provider retries: %v", err)
	}

	s, f, st, b, _ = setup(map[string]string{"cactus.yaml": "version: 1\nenvironments: [\n"})
	if err := s.Handle(ctx, b, ev); err != nil || st.n != 0 {
		t.Fatalf("an unparseable cactus.yaml will not improve: %v built=%d", err, st.n)
	}
	if !strings.Contains(st.reject, "CFG100") || st.target.Commit != "abc" || st.target.Ref != "refs/heads/main" {
		t.Fatalf("it is recorded: %q %+v", st.reject, st.target)
	}
	s, f, st, b, _ = setup(map[string]string{"cactus.yaml": "version: 9\n"})
	if err := s.Handle(ctx, b, ev); err != nil || st.n != 0 || !strings.Contains(st.reject, "CFG101") {
		t.Fatalf("an invalid cactus.yaml is recorded: %v built=%d %q", err, st.n, st.reject)
	}
	s, f, st, b, _ = setup(nil)
	f.data = []byte("not a zip")
	if err := s.Handle(ctx, b, ev); err != nil || st.n != 0 {
		t.Fatalf("a bad archive: %v", err)
	}
	s, _, st, b, _ = setup(map[string]string{"app.py": "x=1"}) // no cactus.yaml: nothing maps main
	if err := s.Handle(ctx, b, ev); err != nil || st.n != 0 {
		t.Fatalf("no config means no environments: %v built=%d", err, st.n)
	}
}

func TestPublicRepositoriesNeedNoToken(t *testing.T) {
	s, f, _, b, _ := setup(map[string]string{"cactus.yaml": yamlDoc})
	s.Handle(context.Background(), b, projectsync.RefEvent{Repo: repoRef, Kind: projectsync.Branch, Name: "main", SHA: "abc", Action: projectsync.Updated})
	if f.token != "" {
		t.Fatalf("token = %q", f.token)
	}
	s.Secrets = envconn.Registry{}
	if err := s.Handle(context.Background(), b, projectsync.RefEvent{Repo: repoRef, Kind: projectsync.Branch, Name: "main", SHA: "abc", Action: projectsync.Updated}); err != nil {
		t.Fatalf("no secret store: %v", err)
	}
	if !strings.HasSuffix(TokenPath(b.RepositoryID).Path, "/sync/token") {
		t.Fatal("token path")
	}
}

type fakeReporter struct {
	got []projectsync.Status
	sha string
	tok string
	err error
}

func (f *fakeReporter) Report(_ context.Context, _ projectsync.Repo, sha, token string, st projectsync.Status) error {
	f.sha, f.tok = sha, token
	f.got = append(f.got, st)
	return f.err
}

func TestRunProgressBecomesCommitStatuses(t *testing.T) {
	s, _, st, b, mem := setup(map[string]string{"cactus.yaml": yamlDoc})
	rep := &fakeReporter{err: errors.New("github down")}
	s.Reporters, s.PublicURL = map[string]Reporter{"github": rep}, "https://cactus.example/"
	ctx := context.Background()
	ev := projectsync.RefEvent{Repo: repoRef, Kind: projectsync.Branch, Name: "main", SHA: "abc", Action: projectsync.Updated}

	s.Handle(ctx, b, ev) // no token configured: statuses cannot be written
	if st.target.Notify != nil {
		t.Fatal("without a token there is nothing to report with")
	}

	mem.Set(TokenPath(b.RepositoryID), "ghp_token")
	s.Handle(ctx, b, ev)
	st.target.Notify(ingest.NotifyPending, "Building")
	st.target.Notify(ingest.NotifyFailure, "app.py: error [X] bad")
	if len(rep.got) != 2 || rep.sha != "abc" || rep.tok != "ghp_token" {
		t.Fatalf("%+v", rep)
	}
	if got := rep.got[0]; got.State != projectsync.StatePending || got.Context != "cactus/prod" || !strings.HasPrefix(got.TargetURL, "https://cactus.example/api/v1/repositories/") || strings.Contains(got.TargetURL, "//api") {
		t.Fatalf("%+v", got)
	}
	if rep.got[1].State != projectsync.StateFailure || rep.got[1].Description != "app.py: error [X] bad" {
		t.Fatalf("%+v", rep.got[1])
	}
	// a reporting error (github down above) must not panic or propagate: Notify returned normally.
}

type fakeRetirer struct {
	name string
	kind catalog.AliasKind
	err  error
	n    int
}

func (f *fakeRetirer) Retire(_ context.Context, _ crn.CRN, name string, kind catalog.AliasKind) error {
	f.n++
	f.name, f.kind = name, kind
	return f.err
}

func TestClosingAPullRequestTearsItsPreviewDown(t *testing.T) {
	s, f, st, b, _ := setup(map[string]string{"cactus.yaml": yamlDoc})
	ret := &fakeRetirer{}
	s.Retirer = ret
	ctx := context.Background()

	err := s.Handle(ctx, b, projectsync.RefEvent{Repo: repoRef, Kind: projectsync.PullRequest, Action: projectsync.Deleted, PR: &projectsync.PR{Number: 142, Merged: true}})
	if err != nil || ret.name != "acme/shop/142" || ret.kind != catalog.AliasPreview {
		t.Fatalf("%v %+v", err, ret)
	}
	if f.sha != "" || st.n != 0 {
		t.Fatal("teardown needs no fetch and no build")
	}

	ret.n = 0
	for name, ev := range map[string]projectsync.RefEvent{
		"branch": {Repo: repoRef, Kind: projectsync.Branch, Name: "main", Action: projectsync.Deleted},
		"tag":    {Repo: repoRef, Kind: projectsync.Tag, Name: "v1", Action: projectsync.Deleted},
	} {
		if err := s.Handle(ctx, b, ev); err != nil || ret.n != 0 {
			t.Fatalf("%s: deleting it must never retire anything: %v n=%d", name, err, ret.n)
		}
	}

	ret.err = errors.New("db down")
	if err := s.Handle(ctx, b, projectsync.RefEvent{Repo: repoRef, Kind: projectsync.PullRequest, Action: projectsync.Deleted, PR: &projectsync.PR{Number: 1}}); err == nil {
		t.Fatal("a failed teardown must surface so the provider retries")
	}
}
