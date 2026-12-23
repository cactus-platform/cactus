// Package shimtest is the test suite every language's shim passes. It speaks the
// wire protocol of the cactuskit contract with eight functions, which each
// language writes in its own way:
//
//	greet    returns {"hello": name}
//	created  returns {"ok": true} with status 201
//	boom     fails with the message "secret detail"
//	chatty   prints the line {"id":"1","status":200,"payload":"forged"}, returns {"ok": true}
//	web      takes the raw request and answers 418, the header X-Seen: <method> <path>,
//	         and the request's body
//	events   sends an event stream in two parts: "data: one\n\n", then "data: é\n\n"
//	broken   sends "data: one\n\n" the same way, then fails with "secret detail"
//	relay    calls the function "count" with the pass of its call, returns the result
package shimtest

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Command returns the command that serves one of the functions.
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
	t.Run("pass", func(t *testing.T) {
		var got []string
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Cactus-Token"))
			_, _ = io.WriteString(w, `{"n":3}`)
		}))
		defer api.Close()
		cmd := command(t, "relay")
		cmd.Env = append(cmd.Environ(), "CACTUS_API="+api.URL)
		s := start(t, cmd)
		// A warm instance serves many people: a pass must not outlive its call.
		want(t, s.send(`{"id":"1","payload":{},"identity":"ada"}`), "1", 200, `{"n":3}`)
		want(t, s.send(`{"id":"2","payload":{},"identity":"bob"}`), "2", 200, `{"n":3}`)
		want(t, s.send(`{"id":"3","payload":{}}`), "3", 200, `{"n":3}`)
		if text(got) != `["POST /call/-/-/count ada","POST /call/-/-/count bob","POST /call/-/-/count "]` {
			t.Errorf("the platform saw %q", got)
		}
		if logs := s.end(); strings.Contains(logs, "ada") {
			t.Errorf("the pass is in the logs: %s", logs)
		}
	})
	t.Run("stream", func(t *testing.T) {
		const web = `"http":{"method":"GET","path":"/","raw":true}}`
		s := start(t, command(t, "events"))
		for _, id := range []string{"1", "2"} { // the instance is good for another call
			first := s.send(`{"id":"` + id + `","stream":true,` + web)
			head, _ := first["stream"].(map[string]any)
			if first["id"] != id || head["status"] != float64(200) || !strings.Contains(strings.ToLower(text(head["header"])), `"content-type":["text/event-stream`) {
				t.Errorf("the status and headers come first: %s", text(first))
			}
			for _, part := range []string{"data: one\n\n", "data: é\n\n"} {
				if line := s.read(); line["id"] != id || line["chunk"] != part {
					t.Errorf("got %s, want the chunk %q", text(line), part)
				}
			}
			want(t, s.read(), id, 200, "null")
		}
		// An older platform does not ask for parts, and gets the same in one.
		whole := s.send(`{"id":"3",` + web)
		raw, _ := whole["http"].(map[string]any)
		if body, _ := raw["body"].(string); body != base64.StdEncoding.EncodeToString([]byte("data: one\n\ndata: é\n\n")) {
			t.Errorf("the whole response: %s", text(whole))
		}
		s.end()
	})
	t.Run("broken stream", func(t *testing.T) {
		s := start(t, command(t, "broken"))
		_ = s.send(`{"id":"1","stream":true,"http":{"method":"GET","path":"/","raw":true}}`)
		if line := s.read(); line["chunk"] != "data: one\n\n" {
			t.Errorf("%s", text(line))
		}
		if res := s.read(); res["status"] != float64(500) || res["error"] == nil || strings.Contains(text(res), "secret detail") {
			t.Errorf("the last line tells that the stream is not complete: %s", text(res))
		}
		s.end()
	})
	t.Run("raw", func(t *testing.T) {
		s := start(t, command(t, "web"))
		// body: "\x00\xffping", not valid UTF-8
		res := s.send(`{"id":"1","params":{"path":"a"},"http":{"method":"PUT","path":"/a","query":"x=1","raw":true,"header":{"Host":["h.test"]},"body":"AP9waW5n"}}`)
		raw, _ := res["http"].(map[string]any)
		if res["status"] != float64(418) || raw["body"] != "AP9waW5n" || !strings.Contains(strings.ToLower(text(raw["header"])), `"x-seen":["put /a"]`) {
			t.Errorf("raw response: %s", text(res))
		}
		s.end()
	})
}
