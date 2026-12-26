// Package usage measures the CPU and memory of function instances from outside,
// all at once and on a timer: no call waits for it.
package usage

import (
	"bufio"
	"bytes"
	"context"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"cmaestro-api/internal/history"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/sandbox"
)

// Reading is what one instance uses now.
type Reading struct {
	CPU    float64 // percent of one core
	Memory int64   // bytes
}

// Sampler measures instances and stores the result.
type Sampler struct {
	// Every returns the time between two measurements, zero for none.
	Every func(ctx context.Context) time.Duration
	Live  func() map[string]sandbox.Owner
	// Read measures every instance it finds, by name.
	Read     func(ctx context.Context) (map[string]Reading, error)
	Switches func(ctx context.Context, project string) (telemetry.Switches, error)
	Store    func(ctx context.Context, rows []history.UsageRow) error
}

// recheck is how soon a sampler that is off sees that it was turned on.
const recheck = 10 * time.Second

// Run measures until ctx ends.
func (s *Sampler) Run(ctx context.Context) {
	failing := false
	for {
		every := s.Every(ctx)
		wait := every
		if every <= 0 {
			wait = recheck
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(max(wait, time.Second)):
		}
		if every <= 0 {
			continue
		}
		err := s.once(ctx)
		if err != nil && !failing && ctx.Err() == nil {
			log.Printf("usage: measuring the instances: %v", err)
		}
		failing = err != nil
	}
}

func (s *Sampler) once(ctx context.Context) error {
	live := s.Live()
	keep := map[string]time.Duration{}
	for _, o := range live {
		if _, ok := keep[o.Project]; !ok {
			sw, err := s.Switches(ctx, o.Project)
			if err != nil {
				return err
			}
			keep[o.Project] = sw.Calls
		}
	}
	wanted := false
	for _, k := range keep {
		wanted = wanted || k > 0
	}
	if !wanted {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	readings, err := s.Read(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var rows []history.UsageRow
	for name, r := range readings {
		o, ok := live[name]
		if !ok || keep[o.Project] == 0 {
			continue
		}
		rows = append(rows, history.UsageRow{Time: now, Project: o.Project, Environment: o.Environment, Function: o.Function, Instance: name,
			CPU: r.CPU, Memory: r.Memory, Expires: now.Add(keep[o.Project]).Unix()})
	}
	return s.Store(ctx, rows)
}

// Docker reads "docker stats".
func Docker(bin string) func(context.Context) (map[string]Reading, error) {
	if bin == "" {
		bin = "docker"
	}
	return func(ctx context.Context) (map[string]Reading, error) {
		out, err := exec.CommandContext(ctx, bin, "stats", "--no-stream", "--format", "{{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}").Output()
		return parse(out, func(f []string) (string, Reading, bool) {
			if len(f) < 3 {
				return "", Reading{}, false
			}
			cpu, err := strconv.ParseFloat(strings.TrimSuffix(f[1], "%"), 64)
			memory, ok := bytesOf(f[2])
			return f[0], Reading{cpu, memory}, err == nil && ok
		}), err
	}
}

// Pods reads "kubectl top pods", which needs the cluster's metrics-server.
func Pods(bin, kubeContext, namespace string) func(context.Context) (map[string]Reading, error) {
	if bin == "" {
		bin = "kubectl"
	}
	var args []string
	if kubeContext != "" {
		args = append(args, "--context", kubeContext)
	}
	args = append(args, "-n", namespace, "top", "pods", "--no-headers")
	return func(ctx context.Context) (map[string]Reading, error) {
		out, err := exec.CommandContext(ctx, bin, args...).Output()
		return parse(out, func(f []string) (string, Reading, bool) {
			if len(f) < 3 {
				return "", Reading{}, false
			}
			milli, err := strconv.ParseFloat(strings.TrimSuffix(f[1], "m"), 64)
			if !strings.HasSuffix(f[1], "m") {
				milli *= 1000
			}
			memory, ok := bytesOf(f[2])
			return f[0], Reading{milli / 10, memory}, err == nil && ok
		}), err
	}
}

func parse(out []byte, line func([]string) (string, Reading, bool)) map[string]Reading {
	all := map[string]Reading{}
	for sc := bufio.NewScanner(bytes.NewReader(out)); sc.Scan(); {
		if name, r, ok := line(strings.Fields(sc.Text())); ok {
			all[name] = r
		}
	}
	return all
}

// bytesOf reads "12.3MiB" and "23Mi".
func bytesOf(s string) (int64, bool) {
	for _, u := range []struct {
		name string
		size float64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}, {"Gi", 1 << 30}, {"Mi", 1 << 20}, {"Ki", 1 << 10}, {"B", 1}, {"", 1}} {
		if n, ok := strings.CutSuffix(s, u.name); ok {
			v, err := strconv.ParseFloat(n, 64)
			return int64(v * u.size), err == nil
		}
	}
	return 0, false
}
