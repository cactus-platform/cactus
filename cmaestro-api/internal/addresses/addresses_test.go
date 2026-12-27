package addresses

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
)

var (
	shop, twin, dash = uuid.New(), uuid.New(), uuid.New()
	ctx              = context.Background()
)

type world struct {
	*Service
	projects []Project
	reads    int
	down     error
	now      time.Time
	txt      map[string][]string
}

func newWorld() *world {
	w := &world{now: time.Unix(1_800_000_000, 0), txt: map[string][]string{}, projects: []Project{{shop, "shop"}, {twin, "Shop"}, {dash, "my--app"}}}
	w.Service = &Service{
		Table: &Memory{}, Wildcard: Wildcard{Domain: "fn.example.com"}, Public: "https://cactus.fn.example.com",
		Projects: func(context.Context) ([]Project, error) { w.reads++; return w.projects, w.down },
		TXT:      func(_ context.Context, name string) ([]string, error) { return w.txt[name], nil },
		Now:      func() time.Time { return w.now },
	}
	return w
}

func TestHost(t *testing.T) {
	w := newWorld()
	if _, err := w.Add(ctx, shop, "API.shop.example.", "prod", "ada", true); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Add(ctx, twin, "waiting.example.org", "prod", "bob", false); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]struct {
		place Place
		ours  bool
	}{
		"shop--prod.fn.example.com":      {Place{shop, "prod"}, true},
		"SHOP--prod.fn.example.com:8443": {Place{shop, "prod"}, true}, // names in the DNS have no case
		"my--app--dev.fn.example.com":    {Place{dash, "dev"}, true},
		"gone--prod.fn.example.com":      {Place{}, true},
		"shop.fn.example.com":            {Place{}, true},
		"a.shop--prod.fn.example.com":    {Place{}, true},
		"--prod.fn.example.com":          {Place{}, true},
		"fn.example.com":                 {Place{}, true},
		"cactus.fn.example.com":          {Place{}, false}, // the platform, though it is below
		"xfn.example.com":                {Place{}, false},
		"api.shop.example:443":           {Place{shop, "prod"}, true},
		"api.shop.example.":              {Place{shop, "prod"}, true},
		"waiting.example.org":            {Place{}, false},
		"cactus-api":                     {Place{}, false},
		"10.0.0.1:8080":                  {Place{}, false},
		"[::1]:8080":                     {Place{}, false},
		"":                               {Place{}, false},
	} {
		p, found, ours := w.Host(ctx, host)
		if ours != want.ours || found != (want.place != Place{}) || found && p != want.place {
			t.Errorf("%q: %+v %t %t", host, p, found, ours)
		}
	}
	var none *Service
	if _, _, ours := none.Host(ctx, "a.b"); ours {
		t.Error("without addresses every host is the platform")
	}
}

func TestLabels(t *testing.T) {
	seen := map[string]string{}
	for _, project := range []string{"a", "a--b", "a-", "-a", "A", "a.b", "a b", "b", "a---b"} {
		for _, environment := range []string{"prod", "b--c", "c", "-c", "Prod", "o/p/1"} {
			l, ok := Label(project, environment)
			if !ok {
				continue
			}
			if other := seen[l]; other != "" {
				t.Errorf("%s is %s and %s/%s", l, other, project, environment)
			}
			seen[l] = project + "/" + environment
			if p, e, ok := split(l); !ok || p != project || e != environment {
				t.Errorf("%s is read as %s/%s", l, p, e)
			}
		}
	}
	if len(seen) != 8 {
		t.Errorf("%v", seen)
	}
}

func TestProject(t *testing.T) {
	w := newWorld()
	for name, want := range map[string]uuid.UUID{"shop": shop, "Shop": twin, "SHOP": uuid.Nil, shop.String(): shop, uuid.NewString(): uuid.Nil} {
		if id, ok := w.Project(ctx, name); id != want || ok != (want != uuid.Nil) {
			t.Errorf("%s: %s %t", name, id, ok)
		}
	}
	if w.reads != 1 {
		t.Errorf("names that do not exist must not cost a read each: %d", w.reads)
	}
	w.projects = append(w.projects, Project{uuid.New(), "new"})
	w.now = w.now.Add(2 * time.Second)
	if _, ok := w.Project(ctx, "new"); !ok {
		t.Error("a new project is found soon")
	}
	w.down, w.now = errors.New("down"), w.now.Add(time.Hour)
	if _, ok := w.Project(ctx, "new"); !ok {
		t.Error("addresses go on while the database is down")
	}
}

func TestDomains(t *testing.T) {
	w := newWorld()
	for _, host := range []string{"", "shop", "https://a.example", "a.example:80", "a_b.example", "10.0.0.1", "x.fn.example.com", "fn.example.com", "cactus.fn.example.com", "*.example.org", "é.example"} {
		var wrong *ErrHost
		if _, err := w.Add(ctx, shop, host, "prod", "", true); !errors.As(err, &wrong) {
			t.Errorf("%q: %v", host, err)
		}
	}
	d, err := w.Add(ctx, shop, "api.example", "prod", "ada", false)
	if err != nil || d.VerifiedAt != nil {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := w.Verify(ctx, shop, "api.example"); !errors.Is(err, ErrUnverified) {
		t.Error(err)
	}
	// Another project says that it is its own, and must have a record of its own.
	other, err := w.Add(ctx, twin, "api.example", "prod", "bob", false)
	if err != nil || other.Token == d.Token {
		t.Fatalf("%+v %v", other, err)
	}
	name, value := d.Record()
	w.txt[name] = []string{"v=spf1", value}
	if _, err := w.Verify(ctx, twin, "api.example"); !errors.Is(err, ErrUnverified) {
		t.Errorf("the record of another project: %v", err)
	}
	if d, err = w.Verify(ctx, shop, "api.example"); err != nil || d.VerifiedAt == nil {
		t.Fatalf("%+v %v", d, err)
	}
	if p, _, _ := w.Host(ctx, "api.example"); p.Project != shop {
		t.Errorf("%+v", p)
	}
	_, value = other.Record()
	w.txt[name] = []string{value}
	if _, err := w.Verify(ctx, twin, "api.example"); !errors.Is(err, ErrTaken) {
		t.Errorf("one project has a domain: %v", err)
	}
	if d, err = w.Add(ctx, shop, "api.example", "staging", "ada", false); err != nil || d.VerifiedAt == nil {
		t.Errorf("another environment needs no new record: %+v %v", d, err)
	}
	if got := w.Of(ctx, Project{shop, "shop"}, "staging"); !slices.Equal(got, []string{"https://api.example", "https://shop--staging.fn.example.com", "https://cactus.fn.example.com/a/shop/staging"}) {
		t.Error(got)
	}
	if got := w.Of(ctx, Project{twin, "Shop"}, "o/Shop/7"); !slices.Equal(got, []string{"https://cactus.fn.example.com/a/Shop/preview/o/Shop/7"}) {
		t.Error(got)
	}
	if err := w.Remove(ctx, twin, "nope.example"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if err := w.Remove(ctx, shop, "api.example"); err != nil {
		t.Error(err)
	}
	if _, _, ours := w.Host(ctx, "api.example"); ours {
		t.Error("a removed domain leads nowhere at once")
	}
}

func TestParseWildcard(t *testing.T) {
	for in, want := range map[string]Wildcard{"": {}, "*.Fn.example.com": {Domain: "fn.example.com"}, "fn.localhost:8080": {"fn.localhost", "8080"}} {
		if got, err := ParseWildcard(in); err != nil || got != want {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, in := range []string{"https://a.b", "a b", "10.0.0.1"} {
		if _, err := ParseWildcard(in); err == nil {
			t.Errorf("%q", in)
		}
	}
}

// See deployments.TestStores about the Postgres.
func TestTables(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testTable(t, &Memory{}) })
	t.Run("sql", func(t *testing.T) {
		port, _ := strconv.Atoi(os.Getenv("CACTUS_TEST_POSTGRES"))
		if port == 0 {
			t.Skip("CACTUS_TEST_POSTGRES is not set")
		}
		db, err := sql.New(sql.Config{Endpoint: "127.0.0.1", Port: port, Username: "test", Password: "test", Database: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&Domain{}); err != nil {
			t.Fatal(err)
		}
		testTable(t, SQL{db})
	})
}

func testTable(t *testing.T, table Table) {
	a, b, now := uuid.New(), uuid.New(), time.Now()
	host := uuid.NewString() + ".example"
	save := func(project uuid.UUID, environment string, at *time.Time) error {
		return table.Save(ctx, Domain{ProjectID: project, Host: host, Environment: environment, Token: "t", VerifiedAt: at, CreatedAt: now})
	}
	for _, err := range []error{save(a, "prod", nil), save(b, "prod", nil), save(a, "prod", &now), save(a, "dev", &now)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := save(b, "prod", &now); !errors.Is(err, ErrTaken) {
		t.Errorf("%v", err)
	}
	verified, err := table.Verified(ctx)
	verified = slices.DeleteFunc(verified, func(d Domain) bool { return d.Host != host })
	if err != nil || len(verified) != 1 || verified[0].ProjectID != a || verified[0].Environment != "dev" {
		t.Errorf("%+v %v", verified, err)
	}
	if err := table.Delete(ctx, a, host); err != nil {
		t.Error(err)
	}
	if err := save(b, "prod", &now); err != nil {
		t.Errorf("free again: %v", err)
	}
	if err := table.Forget(ctx, b.String()); err != nil {
		t.Error(err)
	}
	if left, err := table.Of(ctx, b); err != nil || len(left) != 0 {
		t.Errorf("%+v %v", left, err)
	}
}
