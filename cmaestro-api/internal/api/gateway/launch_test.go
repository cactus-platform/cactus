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
	launch := PodLauncher(sandbox.PodOptions{Bin: bin, Namespace: "fns"}, API{URL: "http://api"})
	for network, want := range map[string]string{"": "isolated", "isolated": "isolated", "scoped": "isolated", "full": "full", "cactus": "cactus"} {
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
		if got := strings.Contains(string(in), `{"name":"CACTUS_API","value":"http://api"}`); got != (want != "isolated") {
			t.Errorf("network %q: the address of the API is given: %v", network, got)
		}
	}
}

func TestDockerLauncherNetworks(t *testing.T) {
	for _, c := range []struct {
		network string
		api     API
		want    string
	}{
		{"", API{URL: "http://api"}, "--network none"},
		{"cactus", API{}, "--network none"},
		{"cactus", API{URL: "http://api", Network: "to-api"}, "--network to-api"},
		{"cactus", API{URL: "http://api"}, "--network bridge"},
		{"full", API{URL: "http://api", Network: "to-api"}, "--network bridge"},
	} {
		target := endpoint.Target{Image: "f", Spec: lookup.Spec{Network: c.network}}
		_, spec := DockerLauncher("", c.api)(target, []string{"A", "CACTUS_API"})
		cmd := strings.Join(spec.Cmd, " ") + " "
		if !strings.Contains(cmd, c.want+" ") {
			t.Errorf("%q %+v: %s", c.network, c.api, cmd)
		}
		if got := strings.HasSuffix(cmd, "-e CACTUS_API=http://api f "); got != (c.network != "" && c.api.URL != "") {
			t.Errorf("%q: the platform's own address must come last: %s", c.network, cmd)
		}
	}
}
