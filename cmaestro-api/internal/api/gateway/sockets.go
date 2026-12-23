package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/settings"
	"github.com/coder/websocket"
)

// Sockets are the WebSockets this API holds open. What they remember is in
// Sessions; here is only what a process has to keep: the connections themselves.
type Sockets struct {
	// Sessions is nil without a store: then only stateful functions have WebSockets.
	Sessions Sessions

	mu      sync.Mutex
	open    map[string]*Socket
	closing bool
	serving sync.WaitGroup
}

// Place is where a function runs. Its WebSockets are only reachable from there.
type Place struct{ Project, Environment string }

// Socket is one open connection.
type Socket struct {
	ID       string
	Place    Place
	Function string

	conn     *websocket.Conn
	max      int           // largest message, in bytes
	patience time.Duration // how long a client may take to accept a message
	beat     time.Duration
	incoming chan endpoint.Message // closed when the client left
	left     *endpoint.Close       // why; set before incoming is closed
	stop     context.CancelFunc

	reading atomic.Bool
	heard   atomic.Int64 // when the client last sent something
}

// ErrTooLarge is about a message above websocket.max_message.
var ErrTooLarge = errors.New("the message is too large (websocket.max_message)")

var errClosing = errors.New("gateway: shutting down")

// begin counts a request that is about to hold a connection.
func (s *Sockets) begin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return errClosing
	}
	s.serving.Add(1)
	return nil
}

func newID() string { return crn.NewUUID().String() }

// accept answers the client's request, and makes the connection reachable.
func (s *Sockets) accept(w http.ResponseWriter, r *http.Request, c *Socket, set settings.Set) error {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Cactus has no cookies: who connects is known from a token, which a page
		// cannot make a browser send.
		InsecureSkipVerify: true,
		// Browsers refuse a server that ignores the protocols they ask for.
		Subprotocols: strings.FieldsFunc(strings.Join(r.Header.Values("Sec-WebSocket-Protocol"), ","), func(r rune) bool { return r == ',' || r == ' ' }),
	})
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	c.conn, c.stop = conn, stop
	c.max, c.patience, c.beat = set.Int(settings.WebSocketMaxMessage), set.Duration(settings.CallTimeout), set.Duration(settings.StreamHeartbeat)
	c.incoming = make(chan endpoint.Message)
	conn.SetReadLimit(int64(c.max))

	s.mu.Lock()
	if s.open == nil {
		s.open = map[string]*Socket{}
	}
	s.open[c.ID] = c
	closing := s.closing
	s.mu.Unlock()
	go c.read(ctx)
	go c.keepAlive(ctx)
	if closing { // Close did not see it
		go c.Close(websocket.StatusGoingAway, "restarting")
	}
	return nil
}

// drop makes a connection unreachable and frees what it holds.
func (s *Sockets) drop(c *Socket) {
	s.mu.Lock()
	delete(s.open, c.ID)
	s.mu.Unlock()
	c.stop()
	_ = c.conn.CloseNow()
}

// Find returns a connection of a place, nil when there is none.
func (s *Sockets) Find(p Place, id string) *Socket {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.open[id]; c != nil && c.Place == p {
		return c
	}
	return nil
}

// List returns the connections of a place, of one function if it is named.
func (s *Sockets) List(p Place, function string) []*Socket {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Socket
	for _, c := range s.open {
		if c.Place == p && (function == "" || c.Function == function) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b *Socket) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Close ends every connection and waits for their last calls, until ctx ends. No
// new one is accepted.
func (s *Sockets) Close(ctx context.Context) {
	s.mu.Lock()
	s.closing = true
	for _, c := range s.open {
		go c.Close(websocket.StatusGoingAway, "restarting")
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.serving.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// read hands over messages one at a time: a client that sends faster than the
// function works has to wait.
func (c *Socket) read(ctx context.Context) {
	defer close(c.incoming)
	c.left = &endpoint.Close{Code: 1006}
	for {
		c.reading.Store(true)
		kind, data, err := c.conn.Read(ctx)
		c.reading.Store(false)
		c.heard.Store(time.Now().UnixNano())
		if err != nil {
			var e websocket.CloseError
			if errors.As(err, &e) {
				c.left = &endpoint.Close{Code: int(e.Code), Reason: e.Reason}
			}
			return
		}
		m := endpoint.Message{Data: data}
		if kind == websocket.MessageText {
			if !utf8.Valid(data) {
				go c.Close(websocket.StatusInvalidFramePayloadData, "text must be UTF-8")
				return
			}
			m = endpoint.TextMessage(string(data))
		}
		select {
		case c.incoming <- m:
		case <-ctx.Done():
			return
		}
	}
}

// keepAlive finds out about clients that vanished without a word, and keeps
// proxies from closing a connection that is silent.
func (c *Socket) keepAlive(ctx context.Context) {
	tick := time.NewTicker(c.beat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !c.reading.Load() { // a message waits for its turn, and an answer would too
			continue
		}
		asked := time.Now().UnixNano()
		wait, cancel := context.WithTimeout(ctx, c.beat)
		err := c.conn.Ping(wait)
		cancel()
		if err != nil && ctx.Err() == nil && c.reading.Load() && c.heard.Load() < asked {
			_ = c.conn.CloseNow()
			return
		}
	}
}

// Send sends one message.
func (c *Socket) Send(m endpoint.Message) error {
	data, kind := m.Bytes(), websocket.MessageBinary
	if m.Text != nil {
		kind = websocket.MessageText
	}
	if len(data) > c.max {
		return ErrTooLarge
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.patience)
	defer cancel()
	return c.conn.Write(ctx, kind, data)
}

// Close says goodbye to the client.
func (c *Socket) Close(code websocket.StatusCode, reason string) {
	const most = 123 // what fits in the frame
	for len(reason) > most || !utf8.ValidString(reason) {
		reason = strings.ToValidUTF8(reason[:min(len(reason), most)], "")
	}
	if code != websocket.StatusNormalClosure && (code < 1000 || code > 4999 || code == 1004 || code == 1005 || code == 1006 || code == 1015) {
		code = websocket.StatusNormalClosure // not allowed in a frame
	}
	_ = c.conn.Close(code, reason)
}
