package gateway

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/runs"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// registerRuns mounts what functions use to put work in a queue of their own project
// and environment.
func (h *Handler) registerRuns(r chi.Router) {
	docs.Register("POST", "/runs", docs.RouteMeta{ID: "Enqueue", Summary: "Put work in a queue, for a function of the same environment",
		RequestBody: &docs.RequestBody{Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{Type: "object", Required: []string{"queue"}, Properties: map[string]docs.Schema{
			"queue": {Type: "string"}, "input": {Type: "object"}, "delay": {Type: "number"}}}}}},
		Responses: map[string]docs.Response{"202": {Description: "The id of the run"}, "404": {Description: "No function of the environment takes this queue"},
			"409": {Description: "Too many runs led to one another"}, "503": {Description: "No scheduler answers"}}})
	r.Post("/runs", h.enqueue)
}

func (h *Handler) enqueue(w http.ResponseWriter, r *http.Request) {
	p := auth.From(r.Context())
	from := p.Caller().Subject.Function
	if from == nil {
		writeError(w, http.StatusNotFound, "queue_not_found", "only functions use queues here")
		return
	}
	var in struct {
		Queue string          `json:"queue"`
		Input json.RawMessage `json:"input"`
		Delay float64         `json:"delay"` // seconds
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*runs.MaxData)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	if in.Queue == "" {
		writeError(w, http.StatusBadRequest, "invalid_body", "queue is missing")
		return
	}
	if in.Delay < 0 || in.Delay > runs.MaxDelay.Seconds() { // before it overflows
		writeError(w, http.StatusBadRequest, "invalid_delay", "a delay is between 0 and a year")
		return
	}
	project, err := uuid.Parse(from.ID.Project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "internal error")
		return
	}
	id, err := h.Runs.Create(r.Context(), runs.Order{
		Environment: runs.Environment{Project: project, Name: from.ID.Environment}, Queue: in.Queue, Input: in.Input,
		Delay: time.Duration(in.Delay * float64(time.Second)), By: from.ID, Chain: p.Pass.Chain,
	})
	var no *runs.Error
	switch {
	case errors.As(err, &no):
		writeError(w, no.Status, no.Code, no.Message)
	case err != nil:
		if !errors.Is(err, runs.ErrUnavailable) || h.Runs.Scheduler.Installed() {
			log.Printf("gateway: creating a run: %v", err)
		}
		writeError(w, http.StatusServiceUnavailable, "scheduler_unavailable", "no scheduler answers, so the run was not created")
	default:
		writeJSON(w, http.StatusAccepted, map[string]any{"id": id})
	}
}
