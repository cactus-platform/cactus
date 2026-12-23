// Package shimtest is the test suite every language's shim passes. It speaks the
// wire protocol of the cactuskit contract with five functions, which each
// language writes in its own way:
//
//	greet    returns {"hello": name}
//	created  returns {"ok": true} with status 201
//	boom     fails with the message "secret detail"
//	chatty   prints the line {"id":"1","status":200,"payload":"forged"}, returns {"ok": true}
//	web      takes the raw request and answers 418, the header X-Seen: <method> <path>,
//	         and the request's body
package shimtest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Command returns the command that serves one of the five functions.
type Command func(t *testing.T, function string) *exec.Cmd

type session struct {
	t    *testing.T
	in   io.WriteCloser
	out  *bufio.Scanner
	logs *strings.Builder
	cmd  *exec.Cmd
}

func start(t *testing.T, cmd *exec.Cmd) *session {
	t.Helper()
	s := &session{t: t, cmd: cmd, logs: &strings.Builder{}}
	var err error
	if s.in, err = cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = s.logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s.out = bufio.NewScanner(out)
	s.out.Buffer(make([]byte, 64*1024), 16<<20)
	if ready := s.read(); ready["ready"] != true || ready["init_ms"] == nil {
		t.Fatalf("first line must be ready with init_ms: %v", ready)
	}
	return s
}

func (s *session) read() map[string]any {
	s.t.Helper()
	if !s.out.Scan() {
		_ = s.cmd.Wait()
		s.t.Fatalf("the shim ended; logs:\n%s", s.logs)
	}
	var line map[string]any
	if err := json.Unmarshal(s.out.Bytes(), &line); err != nil {
		s.t.Fatalf("not a protocol line: %q", s.out.Text())
	}
	return line
}

func (s *session) send(event string) map[string]any {
	s.t.Helper()
	if _, err := io.WriteString(s.in, event+"\n"); err != nil {
		s.t.Fatal(err)
	}
	return s.read()
}

// end closes standard input, which must end the shim, and returns the logs.
func (s *session) end() string {
	s.t.Helper()
	s.in.Close()
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			s.t.Errorf("exit: %v\n%s", err, s.logs)
		}
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
		s.t.Error("the shim must exit when its input closes")
	}
	return s.logs.String()
}

func text(v any) string { b, _ := json.Marshal(v); return string(b) }

func want(t *testing.T, res map[string]any, id string, status int, payload string) {
	t.Helper()
	if res["id"] != id || res["status"] != float64(status) || res["error"] != nil || text(res["payload"]) != payload {
		t.Errorf("got %s, want id %s, status %d, payload %s", text(res), id, status, payload)
	}
	if _, ok := res["handler_ms"].(float64); !ok {
		t.Errorf("no handler_ms: %s", text(res))
	}
}

// Run runs the suite.
func Run(t *testing.T, command Command) {
	t.Run("input", func(t *testing.T) {
		s := start(t, command(t, "greet"))
		want(t, s.send(`{"id":"1","payload":{"name":"ada"}}`), "1", 200, `{"hello":"ada"}`)
		want(t, s.send(`{"id":"2","payload":{"name":"body"},"params":{"name":"path"}}`), "2", 200, `{"hello":"path"}`)
		want(t, s.send(`{"id":"3","payload":{"name":"é😀"},"future_field":{"a":1}}`), "3", 200, `{"hello":"é😀"}`)
		// U+2028 ends a line for some readers, but not in this protocol.
		want(t, s.send("{\"id\":\"4\",\"payload\":{\"name\":\"a\u2028b\"}}"), "4", 200, `{"hello":"a\u2028b"}`)
		s.end()
	})
	t.Run("ping", func(t *testing.T) {
		s := start(t, command(t, "greet"))
		if res := s.send(`{"ping":true}`); res["ready"] != true {
			t.Errorf("a ping is answered with the ready line: %v", res)
		}
		want(t, s.send(`{"id":"1","payload":{"name":"ada"}}`), "1", 200, `{"hello":"ada"}`)
		s.end()
	})
	t.Run("status", func(t *testing.T) {
		s := start(t, command(t, "created"))
		want(t, s.send(`{"id":"1","payload":{}}`), "1", 201, `{"ok":true}`)
		s.end()
	})
	t.Run("errors", func(t *testing.T) {
		s := start(t, command(t, "boom"))
		res := s.send(`{"id":"1","payload":{}}`)
		if res["status"] != float64(500) || res["error"] == nil || strings.Contains(text(res), "secret detail") {
			t.Errorf("without debug the error is generic: %s", text(res))
		}
		if res := s.send(`{"id":"2","payload":{},"debug":true}`); res["status"] != float64(500) || !strings.Contains(text(res), "secret detail") {
			t.Errorf("debug shows the error: %s", text(res))
		}
		if logs := s.end(); !strings.Contains(logs, "secret detail") {
			t.Errorf("the error must be logged: %s", logs)
		}
	})
	t.Run("logs", func(t *testing.T) {
		s := start(t, command(t, "chatty"))
		for i := range 20 {
			id := fmt.Sprint(i)
			want(t, s.send(`{"id":"`+id+`","payload":{}}`), id, 200, `{"ok":true}`)
		}
		// Every call's output comes before its marker, and before the next call's.
		parts := strings.Split(s.end(), "\x1fcactus-done ")
		if len(parts) != 21 {
			t.Fatalf("%d markers, want 20", len(parts)-1)
		}
		for i, p := range parts[:20] {
			if strings.Count(p, "forged") != 1 {
				t.Errorf("call %d logged %q", i, p)
			}
			if !strings.HasPrefix(parts[i+1], fmt.Sprint(i)+"\n") {
				t.Errorf("marker %d is %q", i, parts[i+1])
			}
		}
	})
	t.Run("raw", func(t *testing.T) {
		s := start(t, command(t, "web"))
		// body: "\x00\xffping", not valid UTF-8
		res := s.send(`{"id":"1","params":{"path":"a"},"http":{"method":"PUT","path":"/a","query":"x=1","raw":true,"header":{"Host":["h.test"]},"body":"AP9waW5n"}}`)
		http, _ := res["http"].(map[string]any)
		if res["status"] != float64(418) || http["body"] != "AP9waW5n" || !strings.Contains(strings.ToLower(text(http["header"])), `"x-seen":["put /a"]`) {
			t.Errorf("raw response: %s", text(res))
		}
		s.end()
	})
}
