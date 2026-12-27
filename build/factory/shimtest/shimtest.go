// Package shimtest is the test suite every language's shim passes. It speaks the
// wire protocol of the cactuskit contract with twelve functions, which each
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
//	chat     a WebSocket. Refuses with 403 at connect when the query has "deny", and
//	         prints "goodbye" at disconnect. "count" adds one to "n" of the session and
//	         returns the session; "boom" does the same and fails; "bye" is returned and
//	         closes with 4001 "enough"; any other message is returned
//	hold     a stateful WebSocket. Refuses the same way. Sends "<n>: <text>" for the
//	         n-th message, and bytes as they are; "stop" closes with 4001 "enough",
//	         "return" just returns; prints "the end" when nothing is left to receive
//	job      returns [name, the id of its Run, the attempt, the queue, the year it was due in],
//	         with "", 0, "" and 0 for what it has not
//	flow     a workflow: calls "charge" with {"id": name} and 3 retries, waits 1 hour, returns
//	         the "id" of what charge returned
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

// usage checks that a reply tells what the call cost.
func (s *session) usage(reply map[string]any) {
	s.t.Helper()
	u, _ := reply["usage"].(map[string]any)
	cpu, ok := u["cpu_ms"].(float64)
	if memory, _ := u["memory"].(float64); !ok || cpu < 0 || memory < 1<<20 || memory > 1<<32 {
		s.t.Errorf("usage: %v", reply["usage"])
	}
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
		first := s.send(`{"id":"1","payload":{"name":"ada"}}`)
		want(t, first, "1", 200, `{"hello":"ada"}`)
		s.usage(first)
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
	t.Run("runs", func(t *testing.T) {
		s := start(t, command(t, "job"))
		want(t, s.send(`{"id":"1","entry":"queue","payload":{"name":"ada"},"run":{"id":"r1","attempt":2,"queue":"mail"}}`), "1", 200, `["ada","r1",2,"mail",0]`)
		want(t, s.send(`{"id":"2","entry":"cron","payload":{},"run":{"id":"r2","attempt":1,"scheduled_at":"2026-06-01T03:00:00Z"}}`), "2", 200, `["","r2",1,"",2026]`)
		want(t, s.send(`{"id":"3","entry":"step","payload":{"name":"bob"},"run":{"id":"r3","attempt":1}}`), "3", 200, `["bob","r3",1,"",0]`)
		// Nobody has to declare everything that a webhook tells.
		want(t, s.send(`{"id":"5","entry":"webhook","payload":{"payload":{"ref":"main"},"event":"push","delivery":"d1"},"run":{"id":"r5","attempt":1}}`), "5", 200, `["","r5",1,"",0]`)
		// The next call has no Run.
		want(t, s.send(`{"id":"4","payload":{"name":"ada"}}`), "4", 200, `["ada","",0,"",0]`)
		s.end()
	})
	t.Run("workflow", func(t *testing.T) {
		s := start(t, command(t, "flow"))
		round := func(id, steps string) map[string]any {
			return s.send(`{"id":"` + id + `","entry":"queue","payload":{"name":"ada"},"run":{"id":"r1","attempt":1},"workflow":{"steps":[` + steps + `]}}`)
		}
		stopped := func(res map[string]any, id, steps string) {
			t.Helper()
			want(t, res, id, 200, "null")
			if res["suspended"] != true || text(res["steps"]) != steps {
				t.Errorf("got %s, want the steps %s", text(res), steps)
			}
		}
		const charged = `{"name":"charge","kind":"call","target":"charge","state":"succeeded","result":{"id":"p1"}}`
		stopped(round("1", ""), "1", `[{"input":{"id":"ada"},"kind":"call","name":"charge","retries":3,"target":"charge"}]`)
		stopped(round("2", strings.Replace(charged, "succeeded", "running", 1)), "2", `[]`)
		stopped(round("3", charged), "3", `[{"kind":"sleep","name":"sleep","target":"","timeout":3600}]`)
		last := round("4", charged+`,{"name":"sleep","kind":"sleep","state":"succeeded"}`)
		want(t, last, "4", 200, `"p1"`)
		if last["suspended"] != nil {
			t.Errorf("it is over: %s", text(last))
		}
		for id, steps := range map[string]string{
			"handler_error":   `{"name":"charge","kind":"call","target":"charge","state":"failed","error":{"code":"handler_error","message":"no"}}`,
			"replay_mismatch": `{"name":"charge","kind":"wait","target":"charge","state":"succeeded"}`,
		} {
			res := round(id, steps)
			failure, _ := res["error"].(map[string]any)
			if res["status"] != 500.0 || res["final"] != true || failure["code"] != id {
				t.Errorf("%s: %s", id, text(res))
			}
		}
		s.end()
	})
	t.Run("websocket", func(t *testing.T) { sockets(t, command) })
	t.Run("stateful", func(t *testing.T) { Stateful(t, command) })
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

func sockets(t *testing.T, command Command) {
	s := start(t, command(t, "chat"))
	id := 0
	call := func(payload string) map[string]any {
		t.Helper()
		id++
		res := s.send(fmt.Sprintf(`{"id":"%d","entry":"websocket","payload":%s}`, id, payload))
		if res["id"] != fmt.Sprint(id) {
			t.Errorf("%s", text(res))
		}
		return res
	}
	is := func(res map[string]any, payload, session string) {
		t.Helper()
		if res["status"] != float64(200) || res["error"] != nil || text(res["payload"]) != payload || text(res["session"]) != session {
			t.Errorf("got %s, want payload %s, session %s", text(res), payload, session)
		}
	}
	if res := call(`{"type":"connect","connection":"c","query":{"deny":"1"},"headers":{}}`); res["status"] != float64(403) {
		t.Errorf("refused: %s", text(res))
	}
	is(call(`{"type":"connect","connection":"c","query":{},"headers":{"x-a":"b"}}`), "null", "null")
	is(call(`{"type":"message","connection":"c","text":"count"}`), `{"n":1}`, `{"n":1}`)
	is(call(`{"type":"message","connection":"c","text":"count","session":{"n":1}}`), `{"n":2}`, `{"n":2}`)
	// Another connection on the same instance starts from nothing.
	is(call(`{"type":"message","connection":"d","text":"count"}`), `{"n":1}`, `{"n":1}`)
	is(call(`{"type":"message","connection":"c","text":"é","session":{"n":1}}`), `"é"`, "null")
	if res := call(`{"type":"message","connection":"c","data":"AP8=","session":{"n":1}}`); res["data"] != "AP8=" || res["session"] != nil {
		t.Errorf("bytes: %s", text(res))
	}
	if res := call(`{"type":"message","connection":"c","text":"bye"}`); text(res["close"]) != `{"code":4001,"reason":"enough"}` || res["payload"] != "bye" {
		t.Errorf("close: %s", text(res))
	}
	if res := call(`{"type":"message","connection":"c","text":"boom","session":{"n":1}}`); res["status"] != float64(500) || res["session"] != nil || strings.Contains(text(res), "secret") {
		t.Errorf("a call that fails changes nothing: %s", text(res))
	}
	is(call(`{"type":"disconnect","connection":"c","session":{"n":1}}`), "null", "null")
	if logs := s.end(); !strings.Contains(logs, "goodbye") {
		t.Errorf("logs: %s", logs)
	}
}

// Stateful runs the part of the suite about "hold".
func Stateful(t *testing.T, command Command) {
	s := start(t, command(t, "hold"))
	write := func(line string) {
		t.Helper()
		if _, err := io.WriteString(s.in, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	connect := func(id, query string) {
		write(`{"id":"` + id + `","entry":"websocket","payload":{"type":"connect","connection":"c","query":` + query + `,"headers":{}}}`)
	}
	next := func(want string) {
		t.Helper()
		if got := text(s.read()); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	end := func(id string, status int, closing string) {
		t.Helper()
		if res := s.read(); res["id"] != id || res["status"] != float64(status) || text(res["close"]) != closing {
			t.Errorf("the end of %s: %s", id, text(res))
		}
	}
	connect("1", `{"deny":"1"}`)
	end("1", 403, "null")

	connect("2", `{}`)
	next(`{"id":"2","stream":{"status":101}}`)
	write(`{"id":"2","message":{"text":"é"}}`)
	next(`{"chunk":"1: é","id":"2"}`)
	time.Sleep(50 * time.Millisecond)
	write(`{"id":"2","message":{"data":"AP8="}}`)
	next(`{"chunk64":"AP8=","id":"2"}`)
	write(`{"id":"2","message":{}}`) // binary and empty
	next(`{"chunk64":"","id":"2"}`)
	write(`{"id":"2","close":{"code":1000}}`)
	end("2", 200, "null")

	connect("3", `{}`)
	next(`{"id":"3","stream":{"status":101}}`)
	write(`{"id":"3","message":{"text":"stop"}}`)
	end("3", 200, `{"code":4001,"reason":"enough"}`)
	// They come too late, and the next connection must not get them.
	write(`{"id":"3","message":{"text":"late"}}`)
	write(`{"id":"3","close":{"code":4001}}`)

	connect("4", `{}`)
	next(`{"id":"4","stream":{"status":101}}`)
	write(`{"id":"4","message":{"text":"return"}}`)
	end("4", 200, "null")

	connect("5", `{}`)
	next(`{"id":"5","stream":{"status":101}}`)
	write(`{"id":"5","message":{"text":"a"}}`)
	next(`{"chunk":"1: a","id":"5"}`)
	write(`{"id":"5","close":{"code":1000}}`)
	end("5", 200, "null")
	if logs := s.end(); strings.Count(logs, "the end") != 3 || strings.Count(logs, "\x1fcactus-done") != 5 {
		t.Errorf("logs: %s", logs)
	}
}
