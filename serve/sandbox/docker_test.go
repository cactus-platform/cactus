package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/serve/endpoint"
)

func TestDockerRunSpec(t *testing.T) {
	s := DockerRun("reg/f:h-1", DockerOptions{Memory: "512Mi", CPU: "500m"})
	cmd := strings.Join(s.Cmd, " ")
	for _, want := range []string{"docker run -i --rm --name cactus-", "--network none", "--cap-drop ALL", "no-new-privileges", "--memory 512m", "--cpus 0.5", "reg/f:h-1"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("missing %q in %s", want, cmd)
		}
	}
	if s.Cmd[len(s.Cmd)-1] != "reg/f:h-1" || s.Cleanup == nil {
		t.Fatalf("spec: %+v", s)
	}
	open := DockerRun("img", DockerOptions{Network: "bridge"})
	if !strings.Contains(strings.Join(open.Cmd, " "), "--network bridge") || strings.Contains(strings.Join(open.Cmd, " "), "--memory") {
		t.Fatalf("options: %v", open.Cmd)
	}
	if a, b := DockerRun("i", DockerOptions{}), DockerRun("i", DockerOptions{}); a.Cmd[5] == b.Cmd[5] {
		t.Fatal("container names must be unique")
	}
}

func TestDockerRunEnvPassesNamesOnly(t *testing.T) {
	s := DockerRun("img", DockerOptions{EnvNames: []string{"DB_URL", "LOG_LEVEL"}})
	cmd := strings.Join(s.Cmd, " ")
	if !strings.Contains(cmd, "-e DB_URL -e LOG_LEVEL img") || strings.Contains(cmd, "=") {
		t.Fatalf("only names may appear on the command line: %s", cmd)
	}
}

func TestQuantityConversion(t *testing.T) {
	for in, want := range map[string]string{"256Mi": "256m", "1Gi": "1g", "64Ki": "64k", "128m": "128m", "": ""} {
		if got := dockerMemory(in); got != want {
			t.Errorf("memory %q = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"250m": "0.25", "2": "2", "": "", "0m": "", "xm": ""} {
		if got := dockerCPUs(in); got != want {
			t.Errorf("cpu %q = %q, want %q", in, got, want)
		}
	}
}

func TestCleanupRunsOnceOnCloseAndKill(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "cleaned")
	s := spec(t, "C.echo", nil)
	count := 0
	s.Cleanup = func() { count++; os.WriteFile(marker, []byte("x"), 0o600) }
	inst, err := ProcessProvider{}.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	inst.Close()
	inst.Close()
	if count != 1 {
		t.Fatalf("cleanup ran %d times after Close", count)
	}

	count = 0
	slow := spec(t, "C.slow", nil)
	slow.Cleanup = func() { count++ }
	inst, _ = ProcessProvider{}.Launch(context.Background(), slow)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	inst.Invoke(ctx, endpoint.Event{ID: "1", Payload: []byte(`{}`)})
	inst.Close()
	if count != 1 {
		t.Fatalf("cleanup ran %d times after kill", count)
	}
}
