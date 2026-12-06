package projectsync

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitHubFetcher(t *testing.T) {
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		switch {
		case strings.Contains(r.URL.Path, "/private"):
			http.Error(w, "nope", http.StatusNotFound)
		case strings.Contains(r.URL.Path, "/broken"):
			http.Error(w, "oops", http.StatusBadGateway)
		default:
			w.Write([]byte("PK-archive"))
		}
	}))
	defer srv.Close()
	f := GitHubFetcher{BaseURL: srv.URL}

	rc, err := f.Fetch(context.Background(), Repo{"github", "acme", "shop"}, "0123abc", "tok")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "PK-archive" || path != "/repos/acme/shop/zipball/0123abc" || auth != "Bearer tok" {
		t.Fatalf("%q %s %q", b, path, auth)
	}
	if _, err := f.Fetch(context.Background(), Repo{"github", "acme", "shop"}, "x", ""); err != nil || auth != "" {
		t.Fatalf("public repositories need no token: %v %q", err, auth)
	}
	if _, err := f.Fetch(context.Background(), Repo{"github", "acme", "private"}, "x", "tok"); err == nil || !strings.Contains(err.Error(), "access token") {
		t.Fatalf("404 explains the likely cause: %v", err)
	}
	if _, err := f.Fetch(context.Background(), Repo{"github", "acme", "broken"}, "x", "tok"); err == nil {
		t.Fatal("5xx must fail")
	}
	if strings.Contains(func() string {
		_, err := f.Fetch(context.Background(), Repo{"github", "acme", "private"}, "x", "supersecret")
		return err.Error()
	}(), "supersecret") {
		t.Fatal("errors must not contain the token")
	}
}

func TestGitHubStatus(t *testing.T) {
	var got map[string]string
	var path, auth string
	status := http.StatusCreated
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	g := GitHubStatus{BaseURL: srv.URL}
	repo := Repo{"github", "acme", "shop"}

	err := g.Report(context.Background(), repo, "abc", "tok", Status{State: StateFailure, Context: "cactus/prod", Description: strings.Repeat("é", 200), TargetURL: "https://x/y"})
	if err != nil || path != "/repos/acme/shop/statuses/abc" || auth != "Bearer tok" {
		t.Fatalf("%v %s %s", err, path, auth)
	}
	if got["state"] != "failure" || got["context"] != "cactus/prod" || got["target_url"] != "https://x/y" || len([]rune(got["description"])) != 140 || !strings.HasSuffix(got["description"], "...") {
		t.Fatalf("%v", got)
	}
	path = ""
	if err := g.Report(context.Background(), repo, "abc", "", Status{State: StatePending}); err != nil || path != "" {
		t.Fatal("without a token nothing is sent")
	}
	status = http.StatusForbidden
	if err := g.Report(context.Background(), repo, "abc", "tok", Status{State: StatePending}); err == nil {
		t.Fatal("non-2xx must be an error")
	}
}
