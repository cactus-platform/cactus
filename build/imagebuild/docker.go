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

// maxOutput is how much of the output an Error keeps: its end, where the reason is.
const maxOutput = 64 << 10

// Error is a build that failed, with the end of what it wrote.
type Error struct {
	Step   string // "docker build" or "docker push"
	Err    error
	Output string
}

func (e *Error) Error() string { return "imagebuild: " + e.Step + ": " + e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// tail keeps the last bytes written to it.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if extra := len(t.b) - 2*maxOutput; extra > 0 { // not on every write
		t.b = append(t.b[:0], t.b[len(t.b)-maxOutput:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	b := t.b
	if len(b) > maxOutput {
		b = b[len(b)-maxOutput:]
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:] // not from the middle of a line
		}
	}
	return strings.ToValidUTF8(strings.ReplaceAll(string(b), "\x00", ""), "\uFFFD")
}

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
	end := &tail{}
	out := io.MultiWriter(end, logs)
	if err := run.Run(ctx, tarball, out, bin, "build", "--tag", image, "--label", "cactus.content-hash="+req.Context.Hash, "-"); err != nil {
		logs.Flush()
		return Result{}, &Error{Step: "docker build", Err: err, Output: end.String()}
	}

	var push bytes.Buffer
	if err := run.Run(ctx, nil, io.MultiWriter(&push, out), bin, "push", image); err != nil {
		logs.Flush()
		return Result{}, &Error{Step: "docker push", Err: err, Output: end.String()}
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
