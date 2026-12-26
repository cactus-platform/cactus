package imagebuild

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/factory"
)

const sum = "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type fakeRunner struct {
	calls   [][]string
	context []string // file names found in the tar given to build
	failOn  string
}

func (f *fakeRunner) Run(_ context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	f.calls = append(f.calls, append([]string{name}, args...))
	if f.failOn == args[0] {
		io.WriteString(out, "boom\n")
		return errors.New("exit 1")
	}
	switch args[0] {
	case "build":
		tr := tar.NewReader(stdin)
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			f.context = append(f.context, h.Name)
		}
		io.WriteString(out, "Step 1/3 : FROM x\nStep 2/3")
		io.WriteString(out, " : RUN y\n")
	case "push":
		io.WriteString(out, "h-abc: digest: "+sum+" size: 1234\n")
	}
	return nil
}

func request(logs io.Writer) Request {
	return Request{
		Repository: "localhost:5001/t/shop/orders",
		Context:    factory.Finalize([]factory.File{{Path: "Dockerfile", Mode: 0o644, Data: []byte("FROM x")}}),
		Logs:       logs,
	}
}

func TestDockerBuildAndPush(t *testing.T) {
	r := &fakeRunner{}
	var logs bytes.Buffer
	req := request(&logs)
	res, err := Docker{Runner: r}.Build(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	wantImage := "localhost:5001/t/shop/orders:" + Tag(req.Context.Hash)
	if res.Image != wantImage || res.Digest != sum || res.Reused {
		t.Fatalf("result: %+v", res)
	}
	if len(r.calls) != 2 || r.calls[0][1] != "build" || r.calls[1][1] != "push" || r.calls[1][2] != wantImage {
		t.Fatalf("calls: %v", r.calls)
	}
	if len(r.context) != 1 || r.context[0] != "Dockerfile" {
		t.Fatalf("tar context: %v", r.context)
	}
	if !strings.Contains(logs.String(), "Step 1/3 : FROM x\nStep 2/3 : RUN y\n") {
		t.Fatalf("logs must be forwarded line by line: %q", logs.String())
	}
}

func TestDockerFailureSurfacesLogs(t *testing.T) {
	var logs bytes.Buffer
	_, err := Docker{Runner: &fakeRunner{failOn: "build"}}.Build(context.Background(), request(&logs))
	if err == nil || !strings.Contains(logs.String(), "boom") {
		t.Fatalf("err=%v logs=%q", err, logs.String())
	}
	var failed *Error
	if !errors.As(err, &failed) || failed.Output != "boom\n" || err.Error() != "imagebuild: docker build: exit 1" {
		t.Fatalf("the error has the output: %#v", err)
	}
	_, err = Docker{Runner: &fakeRunner{failOn: "push"}}.Build(context.Background(), request(nil))
	if err == nil {
		t.Fatal("push failure must fail")
	}
}

type memIndex map[string]string

func (m memIndex) Find(_ context.Context, repo, h string) (string, error) {
	if d, ok := m[repo+"@"+h]; ok {
		return d, nil
	}
	return "", ErrNotFound
}
func (m memIndex) Save(_ context.Context, repo, h, d string) error { m[repo+"@"+h] = d; return nil }

func TestIdempotentReusesDigest(t *testing.T) {
	r := &fakeRunner{}
	b := Idempotent{Index: memIndex{}, Next: Docker{Runner: r}}
	first, err := b.Build(context.Background(), request(nil))
	if err != nil || first.Reused {
		t.Fatalf("first: %+v %v", first, err)
	}
	second, err := b.Build(context.Background(), request(nil))
	if err != nil || !second.Reused || second.Digest != first.Digest {
		t.Fatalf("second must reuse: %+v %v", second, err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("docker must only run for the first build: %v", r.calls)
	}
}

func TestTailKeepsTheEnd(t *testing.T) {
	var w tail
	for i := range 40_000 {
		fmt.Fprintf(&w, "line %d\n", i)
	}
	s := w.String()
	if len(s) > maxOutput || len(s) < maxOutput-20 || !strings.HasPrefix(s, "line ") || !strings.HasSuffix(s, "line 39999\n") {
		t.Fatalf("%d bytes, %q ... %q", len(s), s[:20], s[len(s)-20:])
	}
	w = tail{b: []byte("a\x00\xffb")}
	if s := w.String(); s != "a\uFFFDb" {
		t.Fatalf("text that a database takes: %q", s)
	}
}
