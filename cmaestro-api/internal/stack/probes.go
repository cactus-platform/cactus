package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
)

// OpenBao checks that it is there and not sealed. It needs no token.
func OpenBao(address string) func(context.Context) error {
	return func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(address, "/")+"/v1/sys/health", nil)
		if err != nil {
			return err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case http.StatusOK, http.StatusTooManyRequests, 472, 473: // active, or a standby
			return nil
		case http.StatusServiceUnavailable:
			return errors.New("OpenBao is sealed")
		default:
			return fmt.Errorf("OpenBao answered %d", res.StatusCode)
		}
	}
}

// Builder checks the docker daemon that builds images.
func Builder(bin string) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := docker(ctx, bin, "version", "--format", "{{.Server.Version}}")
		return err
	}
}

// Registry checks the image registry from where it is used: the docker daemon
// that pushes to it. This API may be elsewhere, and not reach it by that name. The
// daemon is asked for an image that does not exist, and a registry that works says so.
func Registry(bin, registry string) func(context.Context) error {
	return func(ctx context.Context) error {
		text, err := docker(ctx, bin, "pull", "--quiet", registry+"/cactus-check:none")
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			for _, answer := range []string{"manifest unknown", "not found", "does not exist", "denied", "unauthorized"} {
				if strings.Contains(text, answer) {
					return nil
				}
			}
		}
		return err
	}
}

func docker(ctx context.Context, bin string, args ...string) (string, error) {
	if bin == "" {
		bin = "docker"
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("docker %s: %w: %s", args[0], err, bytes.TrimSpace(out.Bytes()))
	}
	return out.String(), nil
}
