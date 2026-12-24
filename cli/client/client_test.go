package client

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestZipDirIsDeterministicAndSkipsNoise(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(content), 0o644)
	}
	write("cactus.yaml", "version: 1\n")
	write("src/app.py", "x=1\n")
	write(".git/config", "secret")
	write("node_modules/x/index.js", "x")
	write("__pycache__/a.pyc", "x")
	write("src/b.pyc", "x")
	write(".venv/bin/python", "x")
	write(ProjectFile, "id\n")
	os.Symlink("/etc/passwd", filepath.Join(dir, "link"))

	a, err := ZipDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ZipDir(dir)
	if !bytes.Equal(a, b) {
		t.Fatal("same tree, same archive")
	}
	zr, _ := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "cactus.yaml,src/app.py" {
		t.Fatalf("names = %v", names)
	}
}

func TestProjectFile(t *testing.T) {
	dir := t.TempDir()
	if ReadProject(dir) != "" {
		t.Fatal("empty before deploy")
	}
	WriteProject(dir, "abc-123")
	if ReadProject(dir) != "abc-123" {
		t.Fatal("round trip")
	}
}

func wrap(data any) string {
	b, _ := json.Marshal(map[string]any{"data": data})
	return string(b)
}

func TestUploadStatusAndBind(t *testing.T) {
	var gotName, gotID, gotPath, gotAuth string
	var polls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v1/repositories/":
			r.ParseMultipartForm(1 << 20)
			gotName, gotID = r.FormValue("platform.cactus.repository.name"), r.FormValue("platform.cactus.repository.id")
			f, _, err := r.FormFile("platform.cactus.repository.source")
			if err != nil {
				http.Error(w, "no file", 400)
				return
			}
			f.Close()
			w.WriteHeader(201)
			fmt.Fprint(w, wrap(map[string]any{"status": "pending", "repository": map[string]any{"id": "p-1", "name": "shop"}}))
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v1/repositories/"):
			st := "building"
			if atomic.AddInt32(&polls, 1) >= 3 {
				st = "ready"
			}
			fmt.Fprint(w, wrap(map[string]any{"id": "p-1", "name": "shop", "status": st}))
		case r.Method == "PUT":
			gotPath = r.URL.Path
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			if b["owner"] == "taken" {
				w.WriteHeader(409)
				fmt.Fprint(w, `{"error":{"code":"remote_taken","message":"bound elsewhere"}}`)
				return
			}
			fmt.Fprint(w, wrap(b))
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/", Token: "tok"}
	ctx := context.Background()

	p, err := c.Upload(ctx, "shop", "", strings.NewReader("zip"))
	if err != nil || p.ID != "p-1" || p.Status != "pending" || gotName != "shop" || gotID != "" || gotAuth != "Bearer tok" {
		t.Fatalf("%+v %v name=%q id=%q auth=%q", p, err, gotName, gotID, gotAuth)
	}
	if _, err := c.Upload(ctx, "ignored", "p-1", strings.NewReader("zip")); err != nil || gotID != "p-1" || gotName != "" {
		t.Fatalf("a revision is addressed by id only: %q %q %v", gotID, gotName, err)
	}

	var seen []string
	if err := c.WaitReady(ctx, "p-1", time.Millisecond, func(s string) { seen = append(seen, s) }); err != nil || strings.Join(seen, ",") != "building,ready" {
		t.Fatalf("%v %v", seen, err)
	}

	if err := c.Bind(ctx, "p-1", "github", "acme", "shop"); err != nil || gotPath != "/api/v1/bindings/p-1" {
		t.Fatalf("%v %s", err, gotPath)
	}
	err = c.Bind(ctx, "p-1", "github", "taken", "shop")
	if api, ok := err.(*APIError); !ok || api.Status != 409 || api.Code != "remote_taken" {
		t.Fatalf("%#v", err)
	}
}

func TestWaitReadyReportsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, wrap(map[string]any{"id": "p", "status": "failed"}))
	}))
	defer srv.Close()
	if err := (&Client{BaseURL: srv.URL}).WaitReady(context.Background(), "p", time.Millisecond, nil); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("%v", err)
	}
}

func sse(w http.ResponseWriter, lines ...LogLine) http.Flusher {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	f := w.(http.Flusher)
	for _, l := range lines {
		b, _ := json.Marshal(l)
		fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", l.Seq, b)
	}
	f.Flush()
	return f
}

func TestLogsWithoutFollowStopsWhenQuiet(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		sse(w, LogLine{Seq: 1, Message: "a"}, LogLine{Seq: 2, Message: "b"})
		<-r.Context().Done() // the server never closes: the client must give up by itself
	}))
	defer srv.Close()
	var got []string
	err := (&Client{BaseURL: srv.URL}).Logs(context.Background(), LogFilter{Project: "p", Function: "f", Contains: "x y", Backlog: 20}, false, 100*time.Millisecond, func(l LogLine) { got = append(got, l.Message) })
	if err != nil || strings.Join(got, ",") != "a,b" {
		t.Fatalf("%v %v", got, err)
	}
	for _, want := range []string{"project=p", "function=f", "contains=x+y", "backlog=20"} {
		if !strings.Contains(query, want) {
			t.Fatalf("query %q lacks %q", query, want)
		}
	}
}

func TestFollowResumesAfterADroppedConnection(t *testing.T) {
	var conns int32
	var resumedFrom string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch atomic.AddInt32(&conns, 1) {
		case 1:
			sse(w, LogLine{Seq: 1, Message: "one"}, LogLine{Seq: 2, Message: "two"}) // then the connection ends
		default:
			resumedFrom = r.Header.Get("Last-Event-ID")
			sse(w, LogLine{Seq: 3, Message: "three"})
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var got []string
	done := make(chan error, 1)
	go func() {
		done <- (&Client{BaseURL: srv.URL}).Logs(ctx, LogFilter{Backlog: 10}, true, 0, func(l LogLine) {
			got = append(got, l.Message)
			if l.Seq == 3 {
				cancel()
			}
		})
	}()
	select {
	case err := <-done:
		if err != nil || strings.Join(got, ",") != "one,two,three" || resumedFrom != "2" {
			t.Fatalf("%v %v resumed=%q", got, err, resumedFrom)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("follow did not resume")
	}
}

func TestFollowGivesUpOnClientErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":"BAD_REQUEST","message":"Bad request"}}`)
	}))
	defer srv.Close()
	err := (&Client{BaseURL: srv.URL}).Logs(context.Background(), LogFilter{}, true, 0, func(LogLine) {})
	if api, ok := err.(*APIError); !ok || api.Status != 400 {
		t.Fatalf("a rejected request must not be retried forever: %v", err)
	}
}

func TestInvoke(t *testing.T) {
	var method, path, ctype, dbg string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, ctype, dbg = r.Method, r.URL.EscapedPath(), r.Header.Get("Content-Type"), r.Header.Get("X-Cactus-Debug")
		body = make([]byte, r.ContentLength)
		r.Body.Read(body)
		w.Header().Set("X-Cactus-Invocation-Id", "inv-1")
		w.WriteHeader(201)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	var out bytes.Buffer
	r, err := c.Invoke(context.Background(), "p-1", "preview/acme/shop/142", "POST", "/orders/42", []byte(`{"a":1}`), true, &out)
	if err != nil || r.Status != 201 || r.InvocationID != "inv-1" || out.String() != `{"ok":true}` {
		t.Fatalf("%+v %v", r, err)
	}
	if method != "POST" || path != "/run/p-1/preview/acme/shop/142/orders/42" || ctype != "application/json" || dbg != "1" || string(body) != `{"a":1}` {
		t.Fatalf("%s %s %s %s %s", method, path, ctype, dbg, body)
	}
}
