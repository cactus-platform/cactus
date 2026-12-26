package sandbox

import (
	"os/exec"
	"strconv"
	"strings"

	"github.com/cactus-platform/cactus/id/crn"
)

// DockerOptions configures DockerRun.
type DockerOptions struct {
	Bin     string // "docker" by default
	Network string // "none" (isolated, the default), or a docker network name
	Memory  string // Kubernetes style ("512Mi"); empty means unlimited
	CPU     string // Kubernetes style ("500m", "2"); empty means unlimited
	// EnvNames are variables passed through from the docker client's environment
	// (-e NAME). Only names reach the command line; values come from EnvFunc.
	EnvNames []string
	// Platform are NAME=value settings of the platform. They win over EnvNames
	// and are visible on the command line: never put a secret here.
	Platform []string
}

// dockerHost is the name under which containers reach the machine they run on.
const dockerHost = "host.docker.internal"

// DockerRun returns a LaunchSpec that runs a built function image with
// `docker run -i`. Containers get no network by default and run unprivileged.
// The returned Cleanup removes the container if its client was killed.
func DockerRun(image string, o DockerOptions) LaunchSpec {
	bin := o.Bin
	if bin == "" {
		bin = "docker"
	}
	network := o.Network
	if network == "" {
		network = "none"
	}
	name := "cactus-" + crn.NewUUID().String()
	args := []string{
		"run", "-i", "--rm", "--name", name, "--network", network,
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", "256",
	}
	if m := dockerMemory(o.Memory); m != "" {
		args = append(args, "--memory", m)
	}
	if c := dockerCPUs(o.CPU); c != "" {
		args = append(args, "--cpus", c)
	}
	for _, n := range o.EnvNames {
		args = append(args, "-e", n)
	}
	for _, kv := range o.Platform {
		args = append(args, "-e", kv)
		if strings.Contains(kv, dockerHost) && network == "bridge" {
			args = append(args, "--add-host", dockerHost+":host-gateway") // Docker Desktop has it already, Linux does not
		}
	}
	args = append(args, image)
	return LaunchSpec{
		Name: image, Instance: name,
		Cmd:     append([]string{bin}, args...),
		Cleanup: func() { _ = exec.Command(bin, "rm", "-f", name).Run() },
	}
}

// dockerMemory converts Ki/Mi/Gi quantities to docker's k/m/g suffixes.
func dockerMemory(q string) string {
	for suffix, unit := range map[string]string{"Ki": "k", "Mi": "m", "Gi": "g"} {
		if strings.HasSuffix(q, suffix) {
			return strings.TrimSuffix(q, suffix) + unit
		}
	}
	return q
}

// dockerCPUs converts "500m" to "0.5"; plain numbers pass through.
func dockerCPUs(q string) string {
	if strings.HasSuffix(q, "m") {
		n, err := strconv.Atoi(strings.TrimSuffix(q, "m"))
		if err != nil || n <= 0 {
			return ""
		}
		return strconv.FormatFloat(float64(n)/1000, 'f', -1, 64)
	}
	return q
}
