package logs

import (
	"bufio"
	"cmaestro-api/internal/history"
	"cmaestro-api/internal/ingest"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func server(t *testing.T, bus telemetry.Bus) *httptest.Server {
	t.Helper()
	r := chi.NewRouter()
	h := &Handler{Bus: bus, Heartbeat: 50 * time.Millisecond}
	r.Get("/logs", h.Stream)
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return s
}

type event struct {
	id, name string
	line     telemetry.LogLine
}

// open connects and returns a channel of parsed events.
func open(t *testing.T, url string, hdr map[string]string) (<-chan event, *http.Response, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	out := make(chan event, 16)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		var ev event
		for sc.Scan() {
			switch ln := sc.Text(); {
			case strings.HasPrefix(ln, "id: "):
				ev.id = strings.TrimPrefix(ln, "id: ")
			case strings.HasPrefix(ln, "event: "):
				ev.name = strings.TrimPrefix(ln, "event: ")
			case strings.HasPrefix(ln, "data: "):
				json.Unmarshal([]byte(strings.TrimPrefix(ln, "data: ")), &ev.line)
			case ln == "" && ev.name != "":
				out <- ev
				ev = event{}
			}
		}
	}()
	return out, resp, cancel
}

func next(t *testing.T, ch <-chan event) event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("stream ended")
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for an event")
		return event{}
	}
}

func TestStreamsFilteredLinesLive(t *testing.T) {
	bus := &telemetry.Memory{}
	s := server(t, bus)
	p, other := uuid.New(), uuid.New()

	ch, resp, cancel := open(t, s.URL+"/logs?project="+p.String()+"&backlog=0", nil)
	defer cancel()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type: %v", resp.Header)
	}
	time.Sleep(50 * time.Millisecond) // let the subscription register

	bus.Publish(telemetry.LogLine{Project: ingest.ProjectCRN(other), Function: "f", Message: "not mine"})
	bus.Publish(telemetry.LogLine{Project: ingest.ProjectCRN(p), Function: "f", Message: "hello", Invocation: "inv-1"})
	e := next(t, ch)
	if e.name != "log" || e.line.Message != "hello" || e.line.Invocation != "inv-1" || e.id != "2" {
		t.Fatalf("event: %+v", e)
	}
}

func TestBacklogAndResume(t *testing.T) {
	bus := &telemetry.Memory{}
	s := server(t, bus)
	p := uuid.New()
	for _, m := range []string{"a", "b", "c", "d"} {
		bus.Publish(telemetry.LogLine{Project: ingest.ProjectCRN(p), Message: m})
	}

	ch, _, cancel := open(t, s.URL+"/logs?project="+p.String()+"&backlog=2", nil)
	if a, b := next(t, ch), next(t, ch); a.line.Message != "c" || b.line.Message != "d" {
		t.Fatalf("backlog: %s %s", a.line.Message, b.line.Message)
	}
	cancel()

	// The browser's EventSource reconnects with Last-Event-ID: 2 and gets 3 and 4.
	ch, _, cancel = open(t, s.URL+"/logs?project="+p.String(), map[string]string{"Last-Event-ID": "2"})
	defer cancel()
	if a, b := next(t, ch), next(t, ch); a.line.Message != "c" || b.line.Message != "d" {
		t.Fatalf("resume: %s %s", a.line.Message, b.line.Message)
	}
}

func TestKeepalive(t *testing.T) {
	s := server(t, &telemetry.Memory{})
	_, resp, cancel := open(t, s.URL+"/logs", nil)
	defer cancel()
	rd := bufio.NewReader(resp.Body)
	deadline := time.After(2 * time.Second)
	seen := make(chan string, 1)
	go func() {
		for {
			ln, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(ln, ": keepalive") {
				seen <- ln
				return
			}
		}
	}()
	select {
	case <-seen:
	case <-deadline:
		t.Fatal("no keepalive comment")
	}
}

func TestBadParameters(t *testing.T) {
	s := server(t, &telemetry.Memory{})
	for _, q := range []string{"?project=nope", "?backlog=-1", "?backlog=x"} {
		resp, err := http.Get(s.URL + "/logs" + q)
		if err != nil || resp.StatusCode != 400 {
			t.Errorf("%s: %v %v", q, resp, err)
		}
	}
	req, _ := http.NewRequest("GET", s.URL+"/logs", nil)
	req.Header.Set("Last-Event-ID", "abc")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 400 {
		t.Errorf("bad Last-Event-ID: %v %v", resp, err)
	}
}

func TestLinesWithoutAStream(t *testing.T) {
	bus := &telemetry.Memory{}
	project := uuid.New()
	for _, l := range [][2]string{{"prod", "one"}, {"dev", "two"}, {"prod", "three"}, {"prod", "four"}} {
		bus.Publish(telemetry.LogLine{Project: ingest.ProjectCRN(project), Environment: l[0], Function: "f", Message: l[1]})
	}
	h := &Handler{Bus: bus}
	for query, want := range map[string]string{
		"?project=" + project.String() + "&environment=prod&limit=2": "three four",
		"?environment=dev":             "two",
		"?contains=o":                  "one two four",
		"?project=" + uuid.NewString(): "",
		"?limit=0":                     "400",
		"?project=x":                   "400",
	} {
		w := httptest.NewRecorder()
		h.Lines(w, httptest.NewRequest("GET", "/"+query, nil))
		var out struct{ Data []telemetry.LogLine }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		var got []string
		for _, l := range out.Data {
			got = append(got, l.Message)
		}
		if w.Code == 400 {
			got = []string{"400"}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %v, want %s", query, got, want)
		}
	}
}

func TestRightsAreAskedOnWhatTheFilterSelects(t *testing.T) {
	id := uuid.NewString()
	for query, want := range map[string]string{
		"?project=" + id + "&environment=prod&function=f": id + "/prod/f",
		"?project=" + id:                  id,
		"?project=nonsense&environment=x": "the platform",
		"":                                "the platform",
	} {
		if got := resource(httptest.NewRequest("GET", "/"+query, nil)).String(); got != want {
			t.Errorf("%s: %s", query, got)
		}
	}
}

type kept []history.Line

func (k kept) Lines(context.Context, history.Filter) ([]history.Line, error) { return k, nil }

// The history and the bus share the lines that were just written.
func TestLinesAreNotRepeated(t *testing.T) {
	bus := &telemetry.Memory{}
	project := uuid.New()
	now := time.Now()
	bus.Publish(telemetry.LogLine{Time: now, Project: ingest.ProjectCRN(project), Message: "both"})
	bus.Publish(telemetry.LogLine{Time: now.Add(time.Second), Project: ingest.ProjectCRN(project), Message: "new"})
	h := &Handler{Bus: bus, History: kept{{Seq: 1, Time: now.Add(-time.Hour), Message: "before a restart"}, {Seq: 1, Time: now.Truncate(time.Microsecond), Message: "both"}}}
	w := httptest.NewRecorder()
	h.Lines(w, httptest.NewRequest("GET", "/?since=2h&project="+project.String(), nil))
	var out struct{ Data []telemetry.LogLine }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range out.Data {
		got = append(got, l.Message)
	}
	if strings.Join(got, ",") != "before a restart,both,new" {
		t.Errorf("%v", got)
	}
}
