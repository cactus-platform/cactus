package gateway

import (
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/ingest"
	"cmaestro-api/internal/sessions"
	"cmaestro-api/internal/store"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/settings"
	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

const chats = `
import time
from cactuskit import ApiProtocol, Response, Socket, SocketEvent, cactuize

@cactuize(protocol=ApiProtocol.WS, auth=lambda request: request.headers.get("x-bad") is None)
def chat(event: SocketEvent):
    s = event.session
    if event.type == "connect":
        if event.query.get("deny"):
            return Response("not you", 403)
        s["room"] = event.params["room"]
        return {"welcome": s["room"]} if event.query.get("greet") else None
    if event.type == "disconnect":
        with open("left", "a") as f:
            f.write(s.get("name", "?") + "\n")
        return
    word, _, rest = event.message.partition(" ") if isinstance(event.message, str) else ("bytes", "", "")
    if word == "name":
        s["name"] = rest
        return "ok"
    if word == "who":
        return s
    if word == "bytes":
        return event.message + b"\x00"
    if word == "fail":
        s["name"] = "broken"
        raise ValueError("secret detail")
    if word == "big":
        s["big"] = "x" * int(rest)
    if word == "slow":
        time.sleep(float(rest))
        return "done"
    if word == "bye":
        event.close(4001, "enough")
        return "bye"

@cactuize(protocol=ApiProtocol.WS, stateful=True)
def hold(socket: Socket):
    if socket.query.get("deny"):
        return Response("not you", 403)
    socket.accept()
    n = 0
    for message in socket:
        n += 1
        if message == "stop":
            socket.close(4001, "enough")
        elif message == "fail":
            raise ValueError("secret detail")
        else:
            socket.send(message if isinstance(message, bytes) else f"{n}: {message}")
    with open("held", "a") as f:
        f.write(f"{n} {socket.closed[0]}\n")

@cactuize()
def plain():
    return 1
`

type socketServer struct {
	testing.TB
	URL     string
	Handler *Handler
	Redis   *miniredis.Miniredis
	mu      sync.Mutex
	set     settings.Set
	env     string
	records []invoke.Record
}

func openSockets(t testing.TB) *socketServer {
	t.Helper()
	kit(t)
	server := miniredis.RunT(t)
	client := store.Open(context.Background(), store.Config{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	ws := func(name, path string, stateful bool) lookup.Spec {
		return lookup.Spec{Name: name, Stateful: stateful, Entries: []lookup.Binding{{Kind: "websocket", Params: map[string]string{"path": path}}}}
	}
	inv := realInvoker(t, chats, ws("chat", "/{room}", false), ws("hold", "/", true), httpSpec("plain", "GET"))
	s := &socketServer{TB: t, Redis: server}
	inv.Settings = func(context.Context, string) (settings.Set, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.set, nil
	}
	inv.Record = func(r invoke.Record) { s.mu.Lock(); defer s.mu.Unlock(); s.records = append(s.records, r) }
	s.Handler = &Handler{Invoker: inv, Sockets: &Sockets{Sessions: roomy{sessions.Store{Client: client}}}}
	r := chi.NewRouter()
	r.Use(middleware.Logger, middleware.Recoverer) // they wrap the writer in the real API too
	s.Handler.Register(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.Handler.Sockets.Close(ctx)
	})
	s.URL = srv.URL
	return s
}

// roomy has room: miniredis has no INFO memory. The real check is tested with sessions.
type roomy struct{ sessions.Store }

func (roomy) Room(ctx context.Context, project string, set settings.Set) error {
	if set.Get(settings.SessionProjectShare) == 1 {
		return sessions.ErrShare
	}
	return nil
}

func (s *socketServer) use(set settings.Set) { s.mu.Lock(); defer s.mu.Unlock(); s.set = set }

func (s *socketServer) dial(path string, header ...string) (*client, *http.Response) {
	s.Helper()
	h := http.Header{}
	for i := 0; i < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, res, err := websocket.Dial(ctx, s.URL+"/run/"+ingest.ProjectCRN(project).ID.String()+"/prod/"+path, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		if res == nil {
			s.Fatal(err)
		}
		return nil, res
	}
	conn.SetReadLimit(-1)
	s.Cleanup(func() { _ = conn.CloseNow() })
	return &client{s.TB, conn}, res
}

func (s *socketServer) open(path string) *client {
	s.Helper()
	c, res := s.dial(path)
	if c == nil {
		s.Fatalf("%s: %s", path, res.Status)
	}
	return c
}

type client struct {
	testing.TB
	conn *websocket.Conn
}

func (c *client) say(text string) {
	c.Helper()
	if err := c.conn.Write(context.Background(), websocket.MessageText, []byte(text)); err != nil {
		c.Fatal(err)
	}
}

func (c *client) read() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, b, err := c.conn.Read(ctx)
	return string(b), err
}

func (c *client) hears(want string) {
	c.Helper()
	if got, err := c.read(); err != nil || got != want {
		c.Errorf("got %q %v, want %q", got, err, want)
	}
}

func (c *client) ends(code websocket.StatusCode, reason string) {
	c.Helper()
	text, err := c.read()
	var e websocket.CloseError
	if !errors.As(err, &e) || e.Code != code || e.Reason != reason {
		c.Errorf("%q %v, want the end %d %q", text, err, code, reason)
	}
}

// eventually waits for something that happens after a connection ended.
func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for range 250 {
		if is() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("never happened: %s", what)
}

func TestSocketDialog(t *testing.T) {
	s := openSockets(t)
	c := s.open("chat/red?greet=1")
	c.hears(`{"welcome":"red"}`)
	c.say("name ada")
	c.hears("ok")
	c.say("fail")
	if got, _ := c.read(); !strings.Contains(got, `"handler_error"`) || strings.Contains(got, "secret") {
		t.Errorf("%s", got)
	}
	c.say("who") // the failed call changed nothing, and the connection goes on
	c.hears(`{"room":"red","name":"ada"}`)
	_ = c.conn.Write(context.Background(), websocket.MessageBinary, []byte{0xff})
	c.hears("\xff\x00")
	c.say("bye")
	c.hears("bye")
	c.ends(4001, "enough")
	eventually(t, "the session is deleted", func() bool { return len(s.Redis.Keys()) == 1 && s.Redis.HGet("sessions", "total") == "0" })
	eventually(t, "the connection is forgotten", func() bool { return len(s.Handler.Sockets.open) == 0 })
	eventually(t, "connect, 5 messages and disconnect are calls", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.records) == 7 })
}

func TestSocketsDoNotShareSessions(t *testing.T) {
	s := openSockets(t)
	var wg sync.WaitGroup
	for i := range 12 {
		c := s.open("chat/room" + fmt.Sprint(i))
		wg.Go(func() {
			name := fmt.Sprintf("user%d", i)
			c.say("name " + name)
			c.hears("ok")
			for range 5 {
				c.say("who")
				c.hears(fmt.Sprintf(`{"room":"room%d","name":"%s"}`, i, name))
			}
		})
	}
	wg.Wait()
}

func TestSocketRefusals(t *testing.T) {
	s := openSockets(t)
	for path, want := range map[string]struct {
		status int
		body   string
	}{
		"chat/red?deny=1": {403, "not you"}, "hold?deny=1": {403, "not you"}, "plain": {200, "1"}, "nothing": {404, "route_not_found"},
	} {
		c, res := s.dial(path)
		b, _ := io.ReadAll(res.Body)
		if c != nil || res.StatusCode != want.status || !strings.Contains(string(b), want.body) {
			t.Errorf("%s: %s %s", path, res.Status, b)
		}
	}
	if _, res := s.dial("chat/red", "X-Bad", "1"); res.StatusCode != 401 {
		t.Errorf("auth: %s", res.Status)
	}
	res, err := http.Get(s.URL + "/run/" + ingest.ProjectCRN(project).ID.String() + "/prod/chat/red")
	if err != nil || res.StatusCode != 426 {
		t.Errorf("a plain request: %v %v", res, err)
	}
	s.use(settings.Set{}.With(settings.SessionProjectShare, 1))
	if _, res := s.dial("chat/red"); res.StatusCode != 503 {
		t.Errorf("no room: %s", res.Status)
	}
	s.Handler.Sockets.Sessions = nil
	if _, res := s.dial("chat/red"); res.StatusCode != 503 {
		t.Errorf("no store: %s", res.Status)
	}
	s.open("hold").say("a") // needs none
}

func TestSocketLimits(t *testing.T) {
	s := openSockets(t)
	s.use(settings.Set{}.With(settings.SessionMaxSize, 100).With(settings.WebSocketMaxMessage, 1000).With(settings.WebSocketMaxStateful, 1))
	c := s.open("chat/red")
	c.say("name ada")
	c.hears("ok")
	c.say("big 200")
	if got, _ := c.read(); !strings.Contains(got, "session_too_large") {
		t.Errorf("%s", got)
	}
	c.say("who") // the session from before is whole
	c.hears(`{"room":"red","name":"ada"}`)
	c.say("name " + strings.Repeat("x", 2000))
	c.ends(websocket.StatusMessageTooBig, "read limited at 1001 bytes")

	h := s.open("hold")
	if _, res := s.dial("hold"); res.StatusCode != 429 {
		t.Errorf("a second stateful connection: %s", res.Status)
	}
	s.use(settings.Set{}.With(settings.WebSocketMaxStateful, 0))
	h.say("a") // a lower limit leaves open connections alone
	h.hears("1: a")
}

func TestSocketStoreDown(t *testing.T) {
	s := openSockets(t)
	c, other := s.open("chat/red"), s.open("chat/blue")
	c.say("name ada")
	c.hears("ok")
	s.Redis.Del("session:" + s.idOf(t, "red"))
	c.say("who") // never with an empty session
	c.ends(websocket.StatusInternalError, "the session is not available")
	s.Redis.Close()
	other.say("who")
	other.ends(websocket.StatusInternalError, "the session is not available")
}

func (s *socketServer) idOf(t *testing.T, room string) string {
	t.Helper()
	for _, k := range s.Redis.Keys() {
		if id, ok := strings.CutPrefix(k, "session:"); ok {
			if v, _ := s.Redis.Get(k); strings.Contains(v, room) {
				return id
			}
		}
	}
	t.Fatal("no session")
	return ""
}

func TestSocketStateful(t *testing.T) {
	s := openSockets(t)
	a, b := s.open("hold"), s.open("hold")
	for i := range 3 {
		a.say("x")
		a.hears(fmt.Sprintf("%d: x", i+1))
	}
	b.say("y")
	b.hears("1: y")
	_ = b.conn.Write(context.Background(), websocket.MessageBinary, []byte{0xff})
	b.hears("\xff")
	a.say("stop")
	a.ends(4001, "enough")
	again := s.open("hold") // the instance of a is free again, and starts from nothing
	again.say("z")
	again.hears("1: z")
	again.say("fail")
	again.ends(websocket.StatusInternalError, "function raised an exception")
	_ = b.conn.Close(websocket.StatusNormalClosure, "")
	eventually(t, "both calls ended well", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		good := 0
		for _, r := range s.records {
			if r.Status == 200 {
				good++
			}
		}
		return good == 2 && len(s.records) == 3
	})
}

func TestSocketTimeoutBoundsAStatefulConnection(t *testing.T) {
	s := openSockets(t)
	s.use(settings.Set{}.With(settings.CallTimeout, int64(time.Second)))
	c := s.open("hold")
	c.say("a")
	c.hears("1: a")
	start := time.Now()
	if _, err := c.read(); err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("%v after %s", err, time.Since(start))
	}
}

func TestSocketKeepAliveFindsLostClients(t *testing.T) {
	s := openSockets(t)
	s.use(settings.Set{}.With(settings.StreamHeartbeat, int64(100*time.Millisecond)))
	quiet := s.open("chat/red") // does not read, so it does not answer pings
	alive := s.open("chat/blue")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	alive.conn.CloseRead(ctx)
	eventually(t, "the client that is gone is forgotten", func() bool { return len(s.Handler.Sockets.List(s.place(), "")) == 1 })
	time.Sleep(500 * time.Millisecond)
	if left := s.Handler.Sockets.List(s.place(), "chat"); len(left) != 1 {
		t.Errorf("%d connections, want the one that answers", len(left))
	}
	_ = quiet
}

func (s *socketServer) place() Place {
	return Place{Project: ingest.ProjectCRN(project).ID.String(), Environment: "prod"}
}

func TestSocketKeepAliveWaitsForSlowFunctions(t *testing.T) {
	s := openSockets(t)
	s.use(settings.Set{}.With(settings.StreamHeartbeat, int64(50*time.Millisecond)))
	c := s.open("chat/red")
	c.say("slow 0.6")
	c.say("who") // waits for its turn, and the pings with it
	c.hears("done")
	c.hears(`{"room":"red"}`)
}

func TestSocketShutdown(t *testing.T) {
	s := openSockets(t)
	c, h := s.open("chat/red"), s.open("hold")
	c.say("slow 0.3")
	time.Sleep(100 * time.Millisecond)
	done := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.Handler.Sockets.Close(ctx)
		close(done)
	}()
	ended := make(chan struct{})
	go func() { h.ends(websocket.StatusGoingAway, "restarting"); close(ended) }()
	for {
		if _, err := c.read(); err != nil {
			if websocket.CloseStatus(err) != websocket.StatusGoingAway {
				t.Errorf("%v", err)
			}
			break
		}
	}
	<-ended
	<-done
	if keys := s.Redis.Keys(); len(keys) != 1 {
		t.Errorf("sessions are left: %v", keys)
	}
	if _, res := s.dial("chat/red"); res.StatusCode != 503 {
		t.Errorf("while it shuts down: %s", res.Status)
	}
}

// functions says who a pass belongs to.
type functions struct{}

func (functions) Identity(_ context.Context, id access.Resource) (*access.Function, error) {
	return &access.Function{ID: id}, nil
}

func TestConnections(t *testing.T) {
	s := openSockets(t)
	keys := pass.Keys{Current: []byte(strings.Repeat("k", 32))}
	s.Handler.Guard = auth.Guard{Auth: &auth.Authenticator{Passes: keys, Functions: functions{}}}
	r := chi.NewRouter()
	s.Handler.Register(r)
	api := httptest.NewServer(r)
	defer api.Close()
	call := func(environment, method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, api.URL+path, strings.NewReader(body))
		if environment != "" {
			token, err := keys.Sign(pass.Pass{Project: s.place().Project, Environment: environment, Function: "news", Expires: time.Now().Add(time.Minute).Unix()})
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(auth.TokenHeader, token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	c, h := s.open("chat/red"), s.open("hold")
	var list struct {
		Connections []struct{ ID, Function string }
	}
	if status, body := call("prod", "GET", "/connections?function=chat", ""); status != 200 || json.Unmarshal([]byte(body), &list) != nil || len(list.Connections) != 1 || list.Connections[0].Function != "chat" {
		t.Fatalf("%d %s", status, body)
	}
	at := "/connections/" + list.Connections[0].ID
	if status, _ := call("prod", "POST", at, `{"text":"news"}`); status != 204 {
		t.Errorf("%d", status)
	}
	c.hears("news")
	if status, _ := call("prod", "POST", at, `{"data":"/w=="}`); status != 204 {
		t.Errorf("%d", status)
	}
	c.hears("\xff")

	// Neither another environment, nor someone who is no function, sees them.
	for _, environment := range []string{"staging", ""} {
		for _, method := range []string{"POST", "DELETE"} {
			if status, _ := call(environment, method, at, `{"text":"x"}`); status != 404 {
				t.Errorf("%q %s: %d", environment, method, status)
			}
		}
	}
	if _, body := call("staging", "GET", "/connections", ""); body != "{\"connections\":[]}\n" {
		t.Errorf("%s", body)
	}
	if status, _ := call("", "GET", "/connections", ""); status != 404 {
		t.Errorf("%d", status)
	}
	for body, want := range map[string]int{`{}`: 400, `no`: 400, `{"text":"` + strings.Repeat("x", 2<<20) + `"}`: 413} {
		if status, _ := call("prod", "POST", at, body); status != want {
			t.Errorf("%.10s: %d, want %d", body, status, want)
		}
	}
	if status, _ := call("prod", "DELETE", at+"?code=1006", ""); status != 400 {
		t.Errorf("%d", status)
	}
	if status, _ := call("prod", "DELETE", at+"?code=4002&reason=moved", ""); status != 204 {
		t.Errorf("%d", status)
	}
	c.ends(4002, "moved")
	eventually(t, "a connection that ended is gone", func() bool { status, _ := call("prod", "POST", at, `{"text":"x"}`); return status == 404 })
	h.say("a")
	h.hears("1: a")
}

// BenchmarkMessage is a message there and back, function included. The store is in
// this process, so a real one adds its trips.
func BenchmarkMessage(b *testing.B) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	s := openSockets(b)
	for name, c := range map[string]*client{"calls": s.open("chat/red"), "stateful": s.open("hold")} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				c.say("who")
				if _, err := c.read(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
