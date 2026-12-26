package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

// PodOptions configures PodRun.
type PodOptions struct {
	Bin       string // "kubectl" by default
	Context   string // kubeconfig context; empty means the current one
	Namespace string // where function pods run (default "cactus-functions")
	Memory    string // Kubernetes quantity ("512Mi"); empty means the namespace default
	CPU       string // Kubernetes quantity ("500m")
	// Network is "isolated" (default: no traffic at all), "cactus" or "full". The cluster's
	// NetworkPolicies enforce it from the pod's cactus.dev/network label.
	Network string
	// EnvNames are the variables whose values EnvFunc returns; they reach the
	// pod through a Secret created next to it, never through a command line.
	EnvNames []string
	// Platform are NAME=value settings of the platform. They win over EnvNames
	// and are visible in the pod: never put a secret here.
	Platform []string
	// ReadyTimeout bounds scheduling plus image pull (default 120s).
	ReadyTimeout time.Duration
}

const (
	// PodLabel marks everything the platform creates, so a janitor can sweep leftovers.
	PodLabel     = "cactus.dev/function"
	NetworkLabel = "cactus.dev/network"
)

// PodRun returns a LaunchSpec that runs a built function image as a pod, driven
// through kubectl, using the same stdin/stdout protocol as the container. The
// pod gets no service account token, runs unprivileged without capabilities and
// is deleted, with its Secret, when the instance closes.
//
// Values from EnvFunc go into a Secret sent on kubectl's standard input.
func PodRun(image string, o PodOptions) LaunchSpec {
	if o.Bin == "" {
		o.Bin = "kubectl"
	}
	if o.Namespace == "" {
		o.Namespace = "cactus-functions"
	}
	if o.Network == "" {
		o.Network = "isolated"
	}
	if o.ReadyTimeout == 0 {
		o.ReadyTimeout = 120 * time.Second
	}
	name := "cactus-fn-" + crn.NewUUID().String()
	kubectl := func(args ...string) []string {
		base := []string{o.Bin}
		if o.Context != "" {
			base = append(base, "--context", o.Context)
		}
		return append(append(base, "-n", o.Namespace), args...)
	}
	run := func(ctx context.Context, stdin []byte, args ...string) error {
		argv := kubectl(args...)
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			// kubectl output can quote manifests; keep only its last line, never the input
			msg := strings.TrimSpace(out.String())
			if i := strings.LastIndex(msg, "\n"); i >= 0 {
				msg = msg[i+1:]
			}
			return fmt.Errorf("kubectl %s: %v: %s", args[0], err, msg)
		}
		return nil
	}
	return LaunchSpec{
		Name: image, Instance: name,
		Cmd:  kubectl("attach", "-i", "-q", "-c", "fn", "pod/"+name),
		Ping: true,
		Before: func(ctx context.Context, env []string) error {
			if len(env) > 0 {
				secret, err := secretManifest(name, o, env)
				if err != nil {
					return err
				}
				if err := run(ctx, secret, "apply", "-f", "-"); err != nil {
					return err
				}
			}
			pod, err := json.Marshal(podManifest(name, image, o, len(env) > 0))
			if err != nil {
				return err
			}
			if err := run(ctx, pod, "apply", "-f", "-"); err != nil {
				return err
			}
			return run(ctx, nil, "wait", "--for=condition=Ready", "pod/"+name, fmt.Sprintf("--timeout=%ds", int(o.ReadyTimeout.Seconds())))
		},
		Exit: func() string {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			argv := kubectl("get", "pod/"+name, "-o", "jsonpath={.status.containerStatuses[0].state.terminated.reason} ({.status.containerStatuses[0].state.terminated.exitCode})")
			out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
			if reason := strings.TrimSpace(string(out)); err == nil && reason != "()" {
				return reason // such as OOMKilled (137)
			}
			return ""
		},
		Cleanup: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = run(ctx, nil, "delete", "pod/"+name, "secret/"+name, "--ignore-not-found", "--wait=false")
		},
	}
}

func labels(name string, o PodOptions) map[string]string {
	return map[string]string{PodLabel: "true", NetworkLabel: o.Network, "app.kubernetes.io/name": "cactus-function", "cactus.dev/instance": name}
}

func secretManifest(name string, o PodOptions, env []string) ([]byte, error) {
	data := map[string]string{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("sandbox: malformed variable")
		}
		data[k] = v
	}
	return json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
		"metadata":   map[string]any{"name": name, "namespace": o.Namespace, "labels": labels(name, o)},
		"stringData": data,
	})
}

func podManifest(name, image string, o PodOptions, withSecret bool) map[string]any {
	limits := map[string]string{}
	if o.Memory != "" {
		limits["memory"] = o.Memory
	}
	if o.CPU != "" {
		limits["cpu"] = o.CPU
	}
	container := map[string]any{
		"name": "fn", "image": image, "imagePullPolicy": "IfNotPresent",
		"stdin": true,
		"securityContext": map[string]any{
			"allowPrivilegeEscalation": false,
			"capabilities":             map[string]any{"drop": []string{"ALL"}},
		},
	}
	if len(limits) > 0 {
		container["resources"] = map[string]any{"limits": limits, "requests": limits}
	}
	if withSecret {
		container["envFrom"] = []any{map[string]any{"secretRef": map[string]any{"name": name}}}
	}
	if len(o.Platform) > 0 {
		var env []any
		for _, kv := range o.Platform {
			k, v, _ := strings.Cut(kv, "=")
			env = append(env, map[string]any{"name": k, "value": v})
		}
		container["env"] = env // wins over envFrom
	}
	return map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": name, "namespace": o.Namespace, "labels": labels(name, o)},
		"spec": map[string]any{
			"restartPolicy":                "Never",
			"automountServiceAccountToken": false,
			"enableServiceLinks":           false,
			"securityContext": map[string]any{
				"runAsNonRoot": true, "runAsUser": 65534, "runAsGroup": 65534,
				"seccompProfile": map[string]any{"type": "RuntimeDefault"},
			},
			"containers": []any{container},
		},
	}
}
