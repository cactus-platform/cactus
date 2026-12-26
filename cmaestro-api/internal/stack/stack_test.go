package stack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRead(t *testing.T) {
	var asked atomic.Int32
	s := &Stack{Version: "v1", Timeout: 50 * time.Millisecond, Keep: 200 * time.Millisecond, Checks: []Check{
		{Name: "good", Needed: "all", Probe: func(context.Context) error { asked.Add(1); return nil }},
		{Name: "bad", Probe: func(context.Context) error { return errors.New("dial 10.1.2.3:5432 as root") }},
		{Name: "hangs", Probe: func(context.Context) error { select {} }},
		{Name: "panics", Probe: func(context.Context) error { panic("x") }},
		{Name: "optional"},
	}}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	r := s.Read(gone)
	if took := time.Since(start); took > time.Second {
		t.Errorf("one that hangs holds up the others: %s", took)
	}
	var got []string
	for _, x := range r.Services {
		got = append(got, x.Name+" "+string(x.State))
	}
	if strings.Join(got, ",") != "good ok,bad down,hangs down,panics down,optional not_set_up" {
		t.Error(got)
	}
	if text, _ := json.Marshal(r); strings.Contains(string(text), "10.1.2.3") || strings.Contains(string(text), "root") {
		t.Errorf("the answer has an address: %s", text)
	}
	s.Read(context.Background())
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times", n)
	}
	time.Sleep(210 * time.Millisecond)
	s.Read(context.Background())
	if n := asked.Load(); n != 2 {
		t.Errorf("asked %d times after a while", n)
	}
}

func TestOpenBao(t *testing.T) {
	for status, works := range map[int]bool{200: true, 429: true, 473: true, 501: false, 503: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/sys/health" {
				t.Errorf("asked for %s", r.URL.Path)
			}
			w.WriteHeader(status)
		}))
		if err := OpenBao(srv.URL + "/")(context.Background()); (err == nil) != works {
			t.Errorf("%d: %v", status, err)
		}
		srv.Close()
	}
}

func TestRegistry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	for text, works := range map[string]bool{
		"Error response from daemon: manifest for r/cactus-check:none not found: manifest unknown": true,
		"failed to resolve reference r/cactus-check:none: not found":                               true,
		"pull access denied for r/cactus-check, repository does not exist":                         true,
		"Get http://r/v2/: dial tcp 127.0.0.1:5001: connect: connection refused":                   false,
		"Cannot connect to the Docker daemon":                                                      false,
	} {
		bin := filepath.Join(t.TempDir(), "docker")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '"+text+"' >&2\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := Registry(bin, "r")(context.Background()); (err == nil) != works {
			t.Errorf("%s: %v", text, err)
		}
	}
	if Registry("/no/such/docker", "r")(context.Background()) == nil || Builder("/no/such/docker")(context.Background()) == nil {
		t.Error("there is no docker")
	}
}
