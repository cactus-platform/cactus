package gateway

import (
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
)

// DockerLauncher returns the invoke.Invoker Launch func that runs a version's
// image with docker. Network defaults to none; only "full" opens a bridge.
// "scoped" stays isolated until the network policy compiler exists.
func DockerLauncher(bin string) func(endpoint.Target, []string) (string, sandbox.LaunchSpec) {
	return func(t endpoint.Target, envNames []string) (string, sandbox.LaunchSpec) {
		network := "none"
		if t.Spec.Network == "full" {
			network = "bridge"
		}
		spec := sandbox.DockerRun(t.Image, sandbox.DockerOptions{
			Bin: bin, Network: network, Memory: t.Spec.Resources.Memory, CPU: t.Spec.Resources.CPU, EnvNames: envNames,
		})
		spec.Name = t.Spec.Name
		return t.Version.String(), spec
	}
}
