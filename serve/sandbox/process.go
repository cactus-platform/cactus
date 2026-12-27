package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

// ProcessProvider runs the shim as a local child process. It speaks the same
// wire protocol as the container image, so it is used for local runs and tests.
type ProcessProvider struct {
	// ReadyTimeout bounds how long a function may take to load (default 30s).
	ReadyTimeout time.Duration
}

// maxLine bounds a line of the protocol. The largest messages are 10 MiB, of which
// JSON makes six times as much in the worst case.
const maxLine = 64 << 20

type request struct {
	ID       string            `json:"id"`
	Entry    string            `json:"entry,omitempty"` // only of a WebSocket function or a Run
	Payload  json.RawMessage   `json:"payload,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Params   map[string]string `json:"params,omitempty"`   // path parameters
	Identity string            `json:"identity,omitempty"` // the pass of the call
	Debug    bool              `json:"debug,omitempty"`

	MaxResponse int  `json:"max_response,omitempty"`
	Stream      bool `json:"stream,omitempty"` // parts of a reply are welcome

	HTTP *endpoint.HTTPRequest `json:"http,omitempty"`
	Run  *endpoint.Run         `json:"run,omitempty"`

	Workflow *endpoint.Replay `json:"workflow,omitempty"`
}

type response struct {
	ID        string          `json:"id"`
	Ready     bool            `json:"ready"`
	InitMS    float64         `json:"init_ms"`
	Status    int             `json:"status"`
	Payload   json.RawMessage `json:"payload"`
	Error     *endpoint.Error `json:"error"`
	HandlerMS float64         `json:"handler_ms"`
	// Usage is what the call cost. Older shims do not send it.
	Usage *struct {
		CPUMS  float64 `json:"cpu_ms"`
		Memory int64   `json:"memory"` // peak of the process, in bytes
	} `json:"usage"`

	HTTP *endpoint.HTTPResponse `json:"http"`

	Session json.RawMessage `json:"session"`
	Data    *[]byte         `json:"data"`
	Close   *endpoint.Close `json:"close"`

	Suspended bool               `json:"suspended"`
	Steps     []endpoint.NewStep `json:"steps"`
	Final     bool               `json:"final"`

	// A line with one of these is a part of the reply, and others follow.
	Stream *struct {
		Status int                 `json:"status"`
		Header map[string][]string `json:"header"`
	} `json:"stream"`
	Chunk   *string `json:"chunk"`
	Chunk64 []byte  `json:"chunk64"`
}

// line is what a call that serves a connection reads after its event.
type line struct {
	ID      string            `json:"id"`
	Message *endpoint.Message `json:"message,omitempty"`
	Close   *endpoint.Close   `json:"close,omitempty"`
}

// feed hands the client's messages to the call id, until it ends. The function
// reads them when it wants: a full pipe slows the client down.
func (i *procInstance) feed(ctx context.Context, id string, s endpoint.Socket) {
	for {
		l := line{ID: id}
		m, err := s.Receive(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			l.Close = &endpoint.Close{Code: 1006}
			_ = errors.As(err, &l.Close)
		} else {
			l.Message = &m
		}
		b, _ := json.Marshal(l)
		if _, werr := i.stdin.Write(append(b, '\n')); werr != nil || err != nil {
			return
		}
	}
}

// pass hands a part of a reply to the client, and reports whether the line was one.
func (r *response) pass(ctx context.Context, ev *endpoint.Event, streaming, more bool) (bool, error) {
	s := ev.Stream
	switch {
	case r.Stream != nil && ev.Socket != nil && !streaming:
		return true, ev.Socket.Accept(ctx)
	case (r.Chunk != nil || r.Chunk64 != nil) && ev.Socket != nil && streaming:
		return true, ev.Socket.Send(endpoint.Message{Text: r.Chunk, Data: r.Chunk64})
	case r.Stream != nil:
		if s == nil || streaming {
			return true, errors.New("sandbox: unexpected stream")
		}
		status := r.Stream.Status
		if status == 0 {
			status = 200
		}
		return true, s.Open(ctx, status, r.Stream.Header)
	case r.Chunk != nil || r.Chunk64 != nil:
		if !streaming {
			return true, errors.New("sandbox: part of a stream that was not opened")
		}
		part := r.Chunk64
		if r.Chunk != nil {
			part = []byte(*r.Chunk)
		}
		return true, s.Write(part, more)
	}
	return false, nil
}

type procInstance struct {
	cleanup sync.Once
	onClean func()
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan []byte
	init    time.Duration
	since   time.Time
	id      string
	exit    func() string

	current atomic.Value // string: id of the running invocation
	done    chan string  // invocation ids whose log lines have all been read

	exited atomic.Bool // the process closed its stdout: it is gone or useless

	mu   sync.Mutex // serializes Invoke
	dead bool
}

// Launch implements Provider.
func (p ProcessProvider) Launch(ctx context.Context, spec LaunchSpec) (Instance, error) {
	if len(spec.Cmd) == 0 {
		return nil, errors.New("sandbox: empty command")
	}
	cmd := exec.Command(spec.Cmd[0], spec.Cmd[1:]...)
	cmd.Dir, cmd.Env = spec.Dir, spec.Env
	o, begun := spec.Seen, time.Now()
	// step gives o what was done since the last step.
	step := func(s telemetry.Stage) {
		if o != nil {
			now := time.Now()
			o.Set(s, begun.Sub(o.Started), now.Sub(begun))
			begun = now
		}
	}
	if spec.EnvFunc != nil || spec.Before != nil {
		var extra []string
		if spec.EnvFunc != nil {
			var err error
			if extra, err = spec.EnvFunc(ctx); err != nil {
				return nil, fmt.Errorf("sandbox: environment for %s: %w", spec.Name, err)
			}
		}
		step(telemetry.StageSecrets)
		if spec.Before != nil {
			if err := spec.Before(ctx, extra); err != nil {
				if spec.Cleanup != nil {
					spec.Cleanup()
				}
				return nil, fmt.Errorf("sandbox: preparing %s: %w", spec.Name, err)
			}
		}
		step(telemetry.StageCreate)
		base := spec.Env
		if base == nil {
			base = os.Environ()
		}
		cmd.Env = append(append([]string(nil), base...), extra...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if spec.Cleanup != nil {
			spec.Cleanup()
		}
		return nil, fmt.Errorf("sandbox: start %s: %w", spec.Name, err)
	}

	inst := &procInstance{cmd: cmd, stdin: stdin, lines: make(chan []byte, 16), done: make(chan string, 16), onClean: spec.Cleanup, since: time.Now(), id: spec.Instance, exit: spec.Exit}
	inst.current.Store("")
	go func() { // real-time logs: forward stderr line by line
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			if id, ok := strings.CutPrefix(sc.Text(), doneMarker); ok {
				select {
				case inst.done <- id:
				default:
				}
				continue
			}
			if spec.Logs != nil {
				fmt.Fprintln(spec.Logs, sc.Text())
			}
			if spec.LogSink != nil {
				spec.LogSink(inst.current.Load().(string), sc.Text())
			}
		}
	}()
	go func() {
		defer close(inst.lines)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), maxLine)
		for sc.Scan() {
			inst.lines <- bytes.Clone(sc.Bytes())
		}
		inst.exited.Store(true)
	}()

	wait := p.ReadyTimeout
	if wait == 0 {
		wait = 30 * time.Second
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	start := time.Now()
	var ping <-chan time.Time
	if spec.Ping {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		ping = t.C
	}
	for {
		select {
		case <-ping:
			_, _ = inst.stdin.Write([]byte("{\"ping\":true}\n"))
			continue
		case line, ok := <-inst.lines:
			var r response
			if !ok || json.Unmarshal(line, &r) != nil || !r.Ready {
				inst.kill()
				return nil, fmt.Errorf("sandbox: %s did not become ready", spec.Name)
			}
			inst.init = time.Since(start)
			if r.InitMS > 0 {
				inst.init = time.Duration(r.InitMS * float64(time.Millisecond))
			}
			step(telemetry.StageReady)
		case <-timer.C:
			inst.kill()
			return nil, fmt.Errorf("sandbox: %s did not become ready within %s", spec.Name, wait)
		case <-ctx.Done():
			inst.kill()
			return nil, ctx.Err()
		}
		return inst, nil
	}
}

func (i *procInstance) InitTime() time.Duration { return i.init }

func (i *procInstance) Since() time.Time { return i.since }

func (i *procInstance) ID() string { return i.id }

// reapGrace is how long a process that closed its output may take to exit.
const reapGrace = 500 * time.Millisecond

// reap is kill for a process that is ending by itself. It tells why.
func (i *procInstance) reap() string {
	i.dead = true
	done := make(chan struct{})
	go func() { _ = i.cmd.Wait(); close(done) }()
	byItself := true
	select {
	case <-done:
	case <-time.After(reapGrace):
		byItself = false
		_ = i.cmd.Process.Kill()
		<-done
	}
	i.clean()
	switch state := i.cmd.ProcessState; {
	case state == nil || !byItself:
		return "closed its output"
	case state.ExitCode() == 137: // docker reports a SIGKILL this way
		return "killed (137), probably for using too much memory"
	default:
		return state.String()
	}
}

// Dead also notices a process that ended by itself between calls (a crash in
// background work, an out-of-memory kill), so the pool never hands it out.
func (i *procInstance) Dead() bool {
	if i.exited.Load() {
		return true
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.dead
}

func (i *procInstance) kill() {
	i.dead = true
	_ = i.cmd.Process.Kill()
	_ = i.cmd.Wait()
	i.clean()
}

func (i *procInstance) clean() {
	if i.onClean != nil {
		i.cleanup.Do(i.onClean)
	}
}

func (i *procInstance) Close() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.dead {
		return nil
	}
	i.dead = true
	_ = i.stdin.Close() // the shim exits when stdin closes
	done := make(chan struct{})
	go func() { _ = i.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = i.cmd.Process.Kill()
		<-done
	}
	i.clean()
	return nil
}

func (i *procInstance) Invoke(ctx context.Context, ev endpoint.Event) (endpoint.Result, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.dead {
		return endpoint.Result{}, errors.New("sandbox: instance is dead")
	}
	i.current.Store(ev.ID)
	defer i.current.Store("")
	entry := ""
	if ev.Entry == endpoint.EntryWebSocket || ev.Run != nil {
		entry = ev.Entry
	}
	b, err := json.Marshal(request{ID: ev.ID, Entry: entry, Payload: ev.Payload, Headers: ev.Headers, Params: ev.Params, Identity: ev.Identity, Debug: ev.Debug, MaxResponse: ev.MaxResponse, Stream: ev.Stream != nil, HTTP: ev.HTTP, Run: ev.Run, Workflow: ev.Workflow})
	if err != nil {
		return endpoint.Result{}, err
	}
	if _, err := i.stdin.Write(append(b, '\n')); err != nil {
		i.kill()
		return endpoint.Result{}, fmt.Errorf("sandbox: write: %w", err)
	}
	streaming := false
	o, sent := ev.Seen, time.Now()
	for {
		select {
		case line, ok := <-i.lines:
			if !ok {
				if o != nil && i.exit != nil && !o.Switches.Off() {
					o.Exit = i.exit()
				}
				if o == nil {
					i.kill()
				} else if why := i.reap(); o.Exit == "" {
					o.Exit = why
				}
				return endpoint.Result{Streamed: streaming}, errors.New("sandbox: instance exited")
			}
			var r response
			if err := json.Unmarshal(line, &r); err != nil {
				i.kill()
				return endpoint.Result{Streamed: streaming}, fmt.Errorf("sandbox: bad response: %w", err)
			}
			if part, err := r.pass(ctx, &ev, streaming, len(i.lines) > 0); err != nil {
				i.kill() // nobody takes the rest
				return endpoint.Result{ID: ev.ID, Streamed: streaming}, err
			} else if part {
				if !streaming && ev.Socket != nil {
					fctx, stop := context.WithCancel(ctx)
					fed := make(chan struct{})
					go func() { defer close(fed); i.feed(fctx, ev.ID, ev.Socket) }()
					// The next call must not get a message of this connection.
					defer func() { stop(); <-fed }()
				}
				if !streaming && o != nil {
					o.FirstByte = time.Since(o.Started)
				}
				streaming = true
				continue
			}
			if r.Ready { // an answer to a late ping during startup
				continue
			}
			if o != nil {
				at, took := sent.Sub(o.Started), time.Duration(r.HandlerMS*float64(time.Millisecond))
				o.Enter(telemetry.StageReply)
				o.Set(telemetry.StageHandler, at, took)
				o.Steps[telemetry.StageReply].At = at + took
				if u := r.Usage; u != nil {
					o.CPU, o.Memory = time.Duration(u.CPUMS*float64(time.Millisecond)), u.Memory
				}
			}
			i.drainLogs(ev.ID)
			return endpoint.Result{ID: r.ID, Status: r.Status, Payload: r.Payload, Error: r.Error, HTTP: r.HTTP, Session: r.Session, Data: r.Data, Close: r.Close, Streamed: streaming,
				Suspended: r.Suspended, Steps: r.Steps, Final: r.Final}, nil
		case <-ctx.Done():
			i.kill() // a late answer could be mistaken for the next call's
			return endpoint.Result{ID: ev.ID, Status: 504, Streamed: streaming, Error: &endpoint.Error{Code: "timeout", Message: "function timed out"}}, nil
		}
	}
}

// doneMarker is written to stderr by the shim after an invocation's last log line.
const doneMarker = "\x1fcactus-done "

// drainLogs waits until every log line of the invocation has been read, so none
// is attributed to the next one or to nobody. Shims that predate the marker
// are covered by the timeout.
func (i *procInstance) drainLogs(id string) {
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case got := <-i.done:
			if got == id {
				return
			}
		case <-timer.C:
			return
		}
	}
}
