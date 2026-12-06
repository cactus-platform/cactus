package gateway

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
)

func TestPodLauncherMapsNetworkAndResources(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "kubectl")
	script := "#!/bin/bash\ncase \"$*\" in *apply*) cat >> " + dir + "/stdin;; esac\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	launch := PodLauncher(sandbox.PodOptions{Bin: bin, Namespace: "fns"})
	for network, want := range map[string]string{"": "isolated", "isolated": "isolated", "scoped": "isolated", "full": "full"} {
		os.Remove(filepath.Join(dir, "stdin"))
		target := endpoint.Target{Image: "reg/f:1", Version: crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion)}
		target.Spec = lookup.Spec{Name: "hello", Network: network}
		target.Spec.Resources.Memory = "128Mi"
		key, spec := launch(target, nil)
		if key == "" || spec.Name != "hello" || !spec.Ping || spec.Before == nil {
			t.Fatalf("%q: %+v", network, spec)
		}
		if got := strings.Join(spec.Cmd, " "); !strings.Contains(got, "-n fns attach") {
			t.Fatalf("%s", got)
		}
		if err := spec.Before(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		in, _ := os.ReadFile(filepath.Join(dir, "stdin"))
		if !strings.Contains(string(in), `"cactus.dev/network":"`+want+`"`) || !strings.Contains(string(in), `"memory":"128Mi"`) {
			t.Errorf("network %q should label the pod %q: %s", network, want, in)
		}
	}
}
