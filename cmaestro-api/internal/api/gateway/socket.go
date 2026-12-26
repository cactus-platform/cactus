package gateway

import (
	"bytes"
	"cmaestro-api/internal/sessions"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/settings"
	"github.com/coder/websocket"
)

// Sessions keeps what a connection remembers (sessions.Store).
type Sessions interface {
	Room(ctx context.Context, project string, set settings.Set) error
	Load(ctx context.Context, connection string) (json.RawMessage, error)
	Save(ctx context.Context, project, connection string, session json.RawMessage) error
	Delete(ctx context.Context, project, connection string) error
}

func wantsSocket(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// connect serves a client that asks for a WebSocket.
func (h *Handler) connect(w http.ResponseWriter, r *http.Request, req invoke.Request, route invoke.SocketRoute) {
	if h.Sockets.begin() != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Cactus is restarting")
		return
	}
	defer h.Sockets.serving.Done()
	req.Method = endpoint.MethodWebSocket
	req.Settings = h.Invoker.ReadSettings(r.Context(), req.Project)
	set, err := req.Settings()
	if err != nil {
		log.Printf("gateway: settings: %v", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the settings cannot be read")
		return
	}
	c := &Socket{ID: newID(), Place: Place{Project: req.Project.ID.String(), Environment: req.Alias}, Function: route.Function}
	if route.Stateful {
		h.serveStateful(w, r, req, c, set)
		return
	}
	switch err := h.room(r.Context(), c.Place.Project, set); {
	case errors.Is(err, sessions.ErrShare), errors.Is(err, sessions.ErrFull):
		log.Printf("gateway: refused a connection to %s of %s: %v", c.Function, c.Place.Project, err)
		writeError(w, http.StatusServiceUnavailable, "no_room", "there is no room for another connection now")
		return
	case err != nil:
		log.Printf("gateway: refused a connection to %s of %s: %v", c.Function, c.Place.Project, err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "sessions cannot be kept now")
		return
	}
	(&dialog{Handler: h, Socket: c, req: req}).serve(w, r, set)
}

func (h *Handler) room(ctx context.Context, project string, set settings.Set) error {
	if h.Sockets.Sessions == nil {
		return errors.New("no store is set up (CMAESTRO_STORE_ENDPOINT)")
	}
	return h.Sockets.Sessions.Room(ctx, project, set)
}

// socketEvent is the event of one call of a WebSocket function.
func socketEvent(r *http.Request, in endpoint.SocketInput) endpoint.Event {
	ev := endpoint.Event{ID: newID(), HTTP: &endpoint.HTTPRequest{}}
	if in.Type == endpoint.SocketConnect {
		in.Query, in.Headers = queryOf(r), headersOf(r)
		ev.Headers, ev.HTTP.Query = in.Headers, r.URL.RawQuery
	}
	ev.Payload, _ = json.Marshal(in)
	return ev
}

// dialog is a connection whose function is not stateful: every message is a call
// of its own, one after the other.
type dialog struct {
	*Handler
	*Socket
	req invoke.Request
	// remembers says that there is a session in the store. When it cannot be read
	// it is lost: going on without it would be wrong.
	remembers, lost bool
	// ending is set once the function closed the connection. What the client sent
	// before it heard of that is dropped.
	ending bool
	// numbers are the settings of the last call, which one trip to the store read.
	numbers func() (settings.Set, error)
}

func (d *dialog) serve(w http.ResponseWriter, r *http.Request, set settings.Set) {
	// A call ends by itself: a client that leaves must not cut it short.
	ctx := context.WithoutCancel(r.Context())
	resp, err := d.call(ctx, r, endpoint.SocketInput{Type: endpoint.SocketConnect})
	if res := resp.Result; err != nil || res.Error != nil || res.Status >= 400 {
		if err != nil {
			resp.Result = endpoint.Result{Status: http.StatusInternalServerError, Error: &endpoint.Error{Code: "internal_error", Message: "internal error"}}
		}
		d.answer(w, r, d.req, resp)
		return
	}
	defer func() {
		if err := d.Sockets.Sessions.Delete(ctx, d.Place.Project, d.ID); err != nil && d.remembers {
			log.Printf("gateway: a session is left in the store: %v", err)
		}
	}()
	defer d.goodbye(ctx, r) // before the session is deleted
	if problem := d.keep(ctx, resp.Result, set); problem != nil {
		writeError(w, http.StatusServiceUnavailable, problem.Code, problem.Message)
		return
	}
	if err := d.Sockets.accept(w, r, d.Socket, set); err != nil {
		return // Accept has answered
	}
	d.reply(resp.Result)
	for m := range d.incoming {
		d.message(ctx, r, m)
	}
	d.Sockets.drop(d.Socket)
}

// call runs the function once, with the session as it is in the store.
func (d *dialog) call(ctx context.Context, r *http.Request, in endpoint.SocketInput) (invoke.Response, error) {
	in.Connection = d.ID
	req := d.req
	req.Connection = d.ID
	req.Event = socketEvent(r, in)
	d.numbers = d.Invoker.ReadSettings(ctx, req.Project)
	req.Settings = d.numbers
	if d.remembers {
		type loaded struct {
			session json.RawMessage
			err     error
		}
		done := make(chan loaded, 1)
		go func() { // while Cactus finds the release and the function
			s, err := d.Sockets.Sessions.Load(ctx, d.ID)
			done <- loaded{s, err}
		}()
		req.Payload = func() (json.RawMessage, error) {
			l := <-done
			if l.err != nil {
				d.lost = true
				go d.Close(websocket.StatusInternalError, "the session is not available")
				return nil, l.err
			}
			in.Session = l.session
			return json.Marshal(in)
		}
	}
	return d.Invoker.Invoke(ctx, req)
}

func (d *dialog) message(ctx context.Context, r *http.Request, m endpoint.Message) {
	if d.lost || d.ending {
		return
	}
	resp, err := d.call(ctx, r, endpoint.SocketInput{Type: endpoint.SocketMessage, Message: m})
	res := resp.Result
	switch {
	case d.lost: // it is being closed
		return
	case err != nil:
		d.complain(&endpoint.Error{Code: "internal_error", Message: "internal error"})
		return
	case res.Error != nil && res.Status == http.StatusNotFound:
		// The function is gone, or this client may not call it any longer.
		d.ending = true
		go d.Close(websocket.StatusPolicyViolation, "no such function")
		return
	case res.Error != nil:
		d.complain(res.Error)
		return
	}
	set, err := d.numbers()
	if err != nil {
		d.complain(&endpoint.Error{Code: "unavailable", Message: "the settings cannot be read"})
		return
	}
	// Saved before the reply: a client that has an answer can rely on it.
	if problem := d.keep(ctx, res, set); problem != nil {
		d.complain(problem)
		return
	}
	d.reply(res)
}

// keep saves the session if the call changed it.
func (d *dialog) keep(ctx context.Context, res endpoint.Result, set settings.Set) *endpoint.Error {
	if len(res.Session) == 0 || string(res.Session) == "null" {
		return nil
	}
	res.Session = compact(res.Session)
	if len(res.Session) > set.Int(settings.SessionMaxSize) {
		return &endpoint.Error{Code: "session_too_large", Message: "the session is too large (session.max_size)"}
	}
	if err := d.Sockets.Sessions.Save(ctx, d.Place.Project, d.ID, res.Session); err != nil {
		log.Printf("gateway: saving a session of %s of %s: %v", d.Function, d.Place.Project, err)
		return &endpoint.Error{Code: "session_not_saved", Message: "the session cannot be saved now"}
	}
	d.remembers = true
	return nil
}

// reply sends what a call returned: text as it is, and any other value as JSON.
func (d *dialog) reply(res endpoint.Result) {
	var err error
	switch text := ""; {
	case res.Data != nil:
		err = d.Send(endpoint.Message{Data: *res.Data})
	case len(res.Payload) == 0 || string(res.Payload) == "null":
	case json.Unmarshal(res.Payload, &text) == nil:
		err = d.Send(endpoint.TextMessage(text))
	default:
		err = d.Send(endpoint.TextMessage(string(compact(res.Payload))))
	}
	if errors.Is(err, ErrTooLarge) {
		d.complain(&endpoint.Error{Code: "response_too_large", Message: err.Error()})
	}
	if res.Close != nil {
		d.ending = true
		go d.Socket.Close(websocket.StatusCode(res.Close.Code), res.Close.Reason)
	}
}

// compact drops the spaces that some languages put in JSON.
func compact(v json.RawMessage) json.RawMessage {
	var out bytes.Buffer
	if json.Compact(&out, v) != nil {
		return v
	}
	return out.Bytes()
}

// complain tells the client that its message failed. The connection stays.
func (d *dialog) complain(e *endpoint.Error) {
	b, _ := json.Marshal(errorBody{Error: e})
	_ = d.Send(endpoint.TextMessage(string(b)))
}

// goodbye tells the function that the client left.
func (d *dialog) goodbye(ctx context.Context, r *http.Request) {
	if d.lost {
		return
	}
	resp, err := d.call(ctx, r, endpoint.SocketInput{Type: endpoint.SocketDisconnect})
	if err != nil || resp.Result.Error != nil {
		log.Printf("gateway: %s of %s failed on disconnect: %v %+v", d.Function, d.Place.Project, err, resp.Result.Error)
	}
}

// held is a connection that one call serves.
type held struct {
	*Socket
	open func() error
	on   bool
}

func (s *held) Accept(context.Context) error {
	err := s.open()
	s.on = err == nil
	return err
}

// Send hides that the client left: the function learns it from Receive, and has some
// time to end properly.
func (s *held) Send(m endpoint.Message) error {
	if err := s.Socket.Send(m); errors.Is(err, ErrTooLarge) {
		return err
	}
	return nil
}

func (s *held) Receive(ctx context.Context) (endpoint.Message, error) {
	select {
	case m, ok := <-s.incoming:
		if !ok {
			return m, s.left
		}
		return m, nil
	case <-ctx.Done():
		return endpoint.Message{}, ctx.Err()
	}
}

// serveStateful gives the connection to an instance of its own.
func (h *Handler) serveStateful(w http.ResponseWriter, r *http.Request, req invoke.Request, c *Socket, set settings.Set) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	s := &held{Socket: c, open: func() error { return h.Sockets.accept(w, r, c, set) }}
	req.Event = socketEvent(r, endpoint.SocketInput{Type: endpoint.SocketConnect, Connection: c.ID})
	req.Connection = c.ID
	req.Event.Socket = &leaving{held: s, grace: set.Duration(settings.CallTimeout), cancel: cancel}
	resp, err := h.Invoker.Invoke(ctx, req)
	if err != nil {
		resp.Result = endpoint.Result{Status: http.StatusInternalServerError, Error: &endpoint.Error{Code: "internal_error", Message: "internal error"}}
	}
	if !s.on {
		h.answer(w, r, req, resp)
		return
	}
	end := &endpoint.Close{Code: int(websocket.StatusNormalClosure)}
	if resp.Result.Close != nil {
		end = resp.Result.Close
	}
	if e := resp.Result.Error; e != nil {
		end = &endpoint.Close{Code: int(websocket.StatusInternalError), Reason: e.Message}
	}
	c.Close(websocket.StatusCode(end.Code), end.Reason)
	h.Sockets.drop(c)
}

// leaving gives a function that ignores that its client left some time to end.
type leaving struct {
	*held
	grace  time.Duration
	cancel context.CancelFunc
}

func (l *leaving) Receive(ctx context.Context) (endpoint.Message, error) {
	m, err := l.held.Receive(ctx)
	if err != nil && ctx.Err() == nil {
		time.AfterFunc(l.grace, l.cancel)
	}
	return m, err
}
