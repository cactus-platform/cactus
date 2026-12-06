package sandbox

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fpy "github.com/cactus-platform/cactus/build/factory/python"
)

// fakeKubectl records its calls and stdin in dir. Its attach starts the real shim
// but drops the shim's first stdout line, like a kubectl attach that connected late.
func fakeKubectl(t *testing.T, failApply bool) (bin, dir string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	dir = t.TempDir()
	os.WriteFile(filepath.Join(dir, "shim.py"), fpy.Shim(), 0o600)
	os.WriteFile(filepath.Join(dir, "mod.py"), []byte(module), 0o600)
	fail := ""
	if failApply {
		fail = `[ "$verb" = apply ] && [ -n "$FAIL_APPLY" ] && { echo 'secret "x" is forbidden'; exit 1; }`
	}
	script := `#!/bin/bash
D="` + dir + `"
args=("$@")
verb=""
for a in "${args[@]}"; do case "$a" in apply|wait|attach|delete) verb=$a; break;; esac; done
echo "${args[*]}" >> "$D/calls"
` + fail + `
case "$verb" in
  apply) cat >> "$D/stdin"; echo >> "$D/stdin" ;;
  attach)
    cd "$D" && CACTUS_TARGET=mod:C.echo PYTHONPATH="$D" python3 shim.py | { read -r _lost; cat; } ;;
esac
exit 0
`
	bin = filepath.Join(dir, "kubectl")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, dir
}

func TestPodRunLaunchesInvokesAndCleansUp(t *testing.T) {
	bin, dir := fakeKubectl(t, false)
	s := PodRun("reg/fn:1", PodOptions{Bin: bin, Context: "prod-cluster", Memory: "256Mi", CPU: "500m"})
	s.EnvFunc = func(context.Context) ([]string, error) { return []string{"API_KEY=sk_live_topsecret"}, nil }
	inst, err := ProcessProvider{ReadyTimeout: 10 * time.Second}.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	res, err := inst.Invoke(context.Background(), event("a", `{"x":1}`, false))
	if err != nil || res.Status != 200 {
		t.Fatalf("a repeated ready line must not be taken for an answer: %+v %v", res, err)
	}
	inst.Close()

	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if strings.Contains(string(calls), "topsecret") {
		t.Fatalf("a secret value reached a command line:\n%s", calls)
	}
	for _, want := range []string{"--context prod-cluster -n cactus-functions apply -f -", "wait --for=condition=Ready pod/cactus-fn-", "attach -i -q -c fn pod/cactus-fn-", "delete pod/cactus-fn-"} {
		if !strings.Contains(string(calls), want) {
			t.Errorf("missing %q in:\n%s", want, calls)
		}
	}
	if strings.Count(string(calls), " apply ") != 2 {
		t.Fatalf("a secret and a pod: %s", calls)
	}

	in, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	docs := strings.Split(strings.TrimSpace(string(in)), "\n")
	var secret, pod map[string]any
	json.Unmarshal([]byte(docs[0]), &secret)
	json.Unmarshal([]byte(docs[1]), &pod)
	if secret["kind"] != "Secret" || secret["stringData"].(map[string]any)["API_KEY"] != "sk_live_topsecret" {
		t.Fatalf("the secret carries the value on stdin: %v", secret)
	}
	spec := pod["spec"].(map[string]any)
	c := spec["containers"].([]any)[0].(map[string]any)
	sc := c["securityContext"].(map[string]any)
	if pod["kind"] != "Pod" || spec["automountServiceAccountToken"] != false || spec["restartPolicy"] != "Never" ||
		c["stdin"] != true || c["image"] != "reg/fn:1" || sc["allowPrivilegeEscalation"] != false ||
		spec["securityContext"].(map[string]any)["runAsNonRoot"] != true || c["envFrom"] == nil {
		t.Fatalf("unexpected pod: %s", docs[1])
	}
	if strings.Contains(docs[1], "topsecret") {
		t.Fatal("the pod manifest must not contain values")
	}
	lim := c["resources"].(map[string]any)["limits"].(map[string]any)
	if lim["memory"] != "256Mi" || lim["cpu"] != "500m" {
		t.Fatalf("%v", lim)
	}
	if pod["metadata"].(map[string]any)["labels"].(map[string]any)[NetworkLabel] != "isolated" {
		t.Fatal("pods are isolated by default")
	}
}

func TestPodRunWithoutVariablesCreatesNoSecret(t *testing.T) {
	bin, dir := fakeKubectl(t, false)
	inst, err := ProcessProvider{ReadyTimeout: 10 * time.Second}.Launch(context.Background(), PodRun("img", PodOptions{Bin: bin, Network: "full"}))
	if err != nil {
		t.Fatal(err)
	}
	inst.Close()
	in, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if strings.Contains(string(in), `"Secret"`) || !strings.Contains(string(in), `"cactus.dev/network":"full"`) {
		t.Fatalf("%s", in)
	}
}

func TestPodRunFailureCleansUpAndHidesInput(t *testing.T) {
	bin, dir := fakeKubectl(t, true)
	t.Setenv("FAIL_APPLY", "1")
	s := PodRun("img", PodOptions{Bin: bin})
	s.EnvFunc = func(context.Context) ([]string, error) { return []string{"K=supersecretvalue"}, nil }
	_, err := ProcessProvider{}.Launch(context.Background(), s)
	if err == nil || strings.Contains(err.Error(), "supersecretvalue") || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("%v", err)
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if !strings.Contains(string(calls), "delete pod/") {
		t.Fatalf("a failed launch must remove what it created: %s", calls)
	}
}

func TestSecretManifestRejectsMalformedVariables(t *testing.T) {
	if _, err := secretManifest("n", PodOptions{}, []string{"NOEQUALS"}); err == nil {
		t.Fatal("must fail")
	}
}
