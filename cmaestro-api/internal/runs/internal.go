package runs

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// Register mounts what the scheduler asks, under /internal/v1. Nobody else has its
// token: these routes share the address of the API, so it is all that protects them.
func (s *Service) Register(r chi.Router) {
	if s == nil || !s.Scheduler.Installed() {
		return
	}
	r.Route("/internal/v1", func(r chi.Router) {
		r.Use(s.scheduler)
		r.Get("/triggers", func(w http.ResponseWriter, r *http.Request) {
			list, skipped, err := s.Triggers(r.Context())
			if err != nil {
				log.Printf("runs: listing triggers: %v", err)
				http.Error(w, "the triggers cannot be read", http.StatusServiceUnavailable)
				return
			}
			write(w, map[string]any{"triggers": list, "skipped": skipped})
		})
		r.Post("/execute", func(w http.ResponseWriter, r *http.Request) {
			var c Call // with the results of all steps, for a workflow
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*MaxData)).Decode(&c); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			write(w, s.Execute(r.Context(), c))
		})
	})
}

func write(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("runs: answering the scheduler: %v", err)
	}
}

func (s *Service) scheduler(next http.Handler) http.Handler {
	want := sha256.Sum256([]byte("Bearer " + s.Scheduler.Token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if s.Scheduler.Token == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			http.Error(w, "only the scheduler may ask", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
