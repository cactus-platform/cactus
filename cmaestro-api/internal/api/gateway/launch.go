package gateway

import (
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
)

// API is how functions reach Cactus.
type API struct {
	// URL of the API as functions see it. Empty: they cannot reach it, and
	// "network: cactus" stays isolated.
	URL string
	// Network is a docker network that leads to the API and nowhere else. Empty
	// when there is none, as when the API runs on the host: functions with
	// "network: cactus" then use the bridge, which also reaches the internet.
	Network string
}

// APIVariable is the environment variable with the address of the API.
const APIVariable = "CACTUS_API"

// variables are the platform's own ones. They win over those of a project, so
// that a setting cannot send a pass to another address.
func (a API) variables(network string) []string {
	if a.URL == "" || network != "cactus" && network != "full" {
		return nil
	}
	return []string{APIVariable + "=" + a.URL}
}

// DockerLauncher returns the invoke.Invoker Launch func that runs a version's
// image with docker. The network defaults to none; "full" opens a bridge and
// "cactus" the way to the API. "scoped" stays isolated until the network policy
// compiler exists.
func DockerLauncher(bin string, api API) func(endpoint.Target, []string) (string, sandbox.LaunchSpec) {
	return func(t endpoint.Target, envNames []string) (string, sandbox.LaunchSpec) {
		network := "none"
		switch {
		case t.Spec.Network == "full":
			network = "bridge"
		case t.Spec.Network == "cactus" && api.URL != "":
			if network = api.Network; network == "" {
				network = "bridge"
			}
		}
		spec := sandbox.DockerRun(t.Image, sandbox.DockerOptions{
			Bin: bin, Network: network, Memory: t.Spec.Resources.Memory, CPU: t.Spec.Resources.CPU, EnvNames: envNames,
			Platform: api.variables(t.Spec.Network),
		})
		spec.Name = t.Spec.Name
		return t.Version.String(), spec
	}
}

// PodLauncher returns the invoke.Invoker Launch func that runs a version's image
// as a Kubernetes pod. The cluster's network policies enforce the network from
// the pod's label; "scoped" stays isolated until the network policy compiler
// exists.
func PodLauncher(o sandbox.PodOptions, api API) func(endpoint.Target, []string) (string, sandbox.LaunchSpec) {
	return func(t endpoint.Target, envNames []string) (string, sandbox.LaunchSpec) {
		opts := o
		opts.Network = "isolated"
		if t.Spec.Network == "full" || t.Spec.Network == "cactus" {
			opts.Network = t.Spec.Network
		}
		opts.Memory, opts.CPU, opts.EnvNames = t.Spec.Resources.Memory, t.Spec.Resources.CPU, envNames
		opts.Platform = api.variables(t.Spec.Network)
		spec := sandbox.PodRun(t.Image, opts)
		spec.Name = t.Spec.Name
		return t.Version.String(), spec
	}
}
