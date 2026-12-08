// Package web shows a standard net/http application running as one function.
package web

import (
	"fmt"
	"io"
	"net/http"
)

var mux = routes()

func routes() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "hello from a Go web app")
	})
	m.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "item %s\n", r.PathValue("id"))
	})
	m.HandleFunc("PUT /upload", func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			http.Error(w, "cannot read body", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, "received %d bytes\n", n)
	})
	return m
}

// Web serves every method and path below /Web.
//
//cactus:function
func Web(w http.ResponseWriter, r *http.Request) { mux.ServeHTTP(w, r) }
