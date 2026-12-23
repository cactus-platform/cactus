package gateway

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/auth"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
)

// registerConnections mounts what functions use to reach open WebSockets. Only the
// functions of the same project and environment can.
func (h *Handler) registerConnections(r chi.Router) {
	if h.Sockets == nil {
		return
	}
	gone := docs.Response{Description: "No such connection in the environment of the calling function"}
	docs.Register("GET", "/connections", docs.RouteMeta{ID: "ListConnections", Summary: "List the open WebSockets, for a function of the same environment",
		Query: []docs.Query{{Name: "function", Description: "only those of this function"}}, Responses: map[string]docs.Response{"200": {Description: "Their ids"}, "404": gone}})
	docs.Register("POST", "/connections/{id}", docs.RouteMeta{ID: "SendToConnection", Summary: "Send a message on a WebSocket, as \"text\" or as base64 \"data\"",
		RequestBody: &docs.RequestBody{Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{Type: "object"}}}},
		Responses:   map[string]docs.Response{"204": {Description: "Sent"}, "404": gone}})
	docs.Register("DELETE", "/connections/{id}", docs.RouteMeta{ID: "CloseConnection", Summary: "Close a WebSocket",
		Query:     []docs.Query{{Name: "code", Description: "1000 by default"}, {Name: "reason", Description: "for the client"}},
		Responses: map[string]docs.Response{"204": {Description: "Closing"}, "404": gone}})
	r.Get("/connections", h.listConnections)
	r.Post("/connections/{id}", h.sendToConnection)
	r.Delete("/connections/{id}", h.closeConnection)
}

// placeOf returns where the calling function runs, false for any other caller.
func placeOf(r *http.Request) (Place, bool) {
	from := auth.From(r.Context()).Caller().Subject.Function
	if from == nil {
		return Place{}, false
	}
	return Place{Project: from.ID.Project, Environment: from.ID.Environment}, true
}

// connection finds the one a request names. Without it the answer is written.
func (h *Handler) connection(w http.ResponseWriter, r *http.Request) *Socket {
	if place, ok := placeOf(r); ok {
		if c := h.Sockets.Find(place, chi.URLParam(r, "id")); c != nil {
			return c
		}
	}
	writeError(w, http.StatusNotFound, "connection_not_found", "no such connection")
	return nil
}

func (h *Handler) listConnections(w http.ResponseWriter, r *http.Request) {
	place, ok := placeOf(r)
	if !ok {
		writeError(w, http.StatusNotFound, "connection_not_found", "only functions have connections")
		return
	}
	type view struct {
		ID       string `json:"id"`
		Function string `json:"function"`
	}
	out := []view{}
	for _, c := range h.Sockets.List(place, r.URL.Query().Get("function")) {
		out = append(out, view{ID: c.ID, Function: c.Function})
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": out})
}

func (h *Handler) sendToConnection(w http.ResponseWriter, r *http.Request) {
	c := h.connection(w, r)
	if c == nil {
		return
	}
	var m endpoint.Message
	// JSON needs six bytes for some characters.
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, int64(c.max)*6+1024)).Decode(&m)
	var large *http.MaxBytesError
	switch {
	case errors.As(err, &large):
		err = ErrTooLarge
	case err != nil || m.Text == nil && m.Data == nil:
		writeError(w, http.StatusBadRequest, "invalid_message", `a message is {"text": "..."} or {"data": "base64"}`)
		return
	default:
		err = c.Send(m)
	}
	switch {
	case errors.Is(err, ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "message_too_large", err.Error())
	case err != nil: // it just closed
		writeError(w, http.StatusNotFound, "connection_not_found", "no such connection")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) closeConnection(w http.ResponseWriter, r *http.Request) {
	c := h.connection(w, r)
	if c == nil {
		return
	}
	code := websocket.StatusNormalClosure
	if text := r.URL.Query().Get("code"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n != 1000 && (n < 3000 || n > 4999) {
			writeError(w, http.StatusBadRequest, "invalid_code", "a code is 1000, or 3000 to 4999")
			return
		}
		code = websocket.StatusCode(n)
	}
	go c.Close(code, r.URL.Query().Get("reason")) // it waits for the client
	w.WriteHeader(http.StatusNoContent)
}
