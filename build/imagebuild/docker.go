package imagebuild

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

// Runner executes a command, feeding stdin and streaming combined output to out.
type Runner interface {
	Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error
}

// ExecRunner runs real processes.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, out, out
	return cmd.Run()
}

// Docker builds with `docker build` and pushes with `docker push`.
type Docker struct {
	Bin    string // "docker" by default
	Runner Runner // ExecRunner by default
}

var digestRe = regexp.MustCompile(`digest: (sha256:[0-9a-f]{64})`)

// Build implements Builder.
func (d Docker) Build(ctx context.Context, req Request) (Result, error) {
	bin, run := d.Bin, d.Runner
	if bin == "" {
		bin = "docker"
	}
	if run == nil {
		run = ExecRunner{}
	}
	image := req.Repository + ":" + Tag(req.Context.Hash)
	tarball, err := req.Context.Tar()
	if err != nil {
		return Result{}, err
	}

	logs := &lineWriter{dst: req.Logs}
	if err := run.Run(ctx, tarball, logs, bin, "build", "--tag", image, "--label", "cactus.content-hash="+req.Context.Hash, "-"); err != nil {
		logs.Flush()
		return Result{}, fmt.Errorf("imagebuild: docker build: %w", err)
	}

	var push bytes.Buffer
	if err := run.Run(ctx, nil, io.MultiWriter(&push, logs), bin, "push", image); err != nil {
		logs.Flush()
		return Result{}, fmt.Errorf("imagebuild: docker push: %w", err)
	}
	logs.Flush()
	m := digestRe.FindStringSubmatch(push.String())
	if m == nil {
		return Result{}, fmt.Errorf("imagebuild: no digest in push output")
	}
	return Result{Image: image, Digest: m[1]}, nil
}

// lineWriter forwards complete lines immediately so logs are real time.
type lineWriter struct {
	dst io.Writer
	buf bytes.Buffer
}

func (w *lineWriter) Write(p []byte) (int, error) {
	if w.dst == nil {
		return len(p), nil
	}
	w.buf.Write(p)
	for {
		line, err := w.buf.ReadString('\n')
		if err != nil {
			w.buf.WriteString(line) // keep the partial line
			break
		}
		if _, werr := io.WriteString(w.dst, line); werr != nil {
			return len(p), werr
		}
	}
	return len(p), nil
}

// Flush writes any trailing partial line.
func (w *lineWriter) Flush() {
	if w.dst != nil && w.buf.Len() > 0 {
		sc := bufio.NewScanner(&w.buf)
		for sc.Scan() {
			io.WriteString(w.dst, strings.TrimRight(sc.Text(), "\n")+"\n")
		}
		w.buf.Reset()
	}
}
