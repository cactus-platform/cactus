package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	httptransport "cmaestro-api/internal/api/transport/http"
	"cmaestro-api/internal/bootstrap"
)

/*
Infrastructure Requirements

|------------------- Infrastructure ------------------|
| Docker Registry | image=registry:3 | exposing=:5001 |
| Redis DB 	   	  | image=redis	     | exposing=:6379 |
|-----------------------------------------------------|

*/

// listenAddr returns the address to listen on. PORT is honored so the API works
// behind portless (named .localhost URLs) and similar dev proxies; 8080 otherwise.
func listenAddr() string {
	if port := os.Getenv("PORT"); port != "" {
		return ":" + port
	}
	return ":8080"
}

func main() {
	//app := config.Load()
	ctx := context.Background()
	app, err := bootstrap.NewFromEnv(ctx)
	if err != nil {
		log.Fatal(err)
	}
	r := httptransport.NewRouter(app)

	// **************************************** SERVICES ****************************************
	// system
	// health
	// status

	// registry
	// List every image hosted on local docker registry

	// registry/create (update-in-place)
	// registry/list
	// registry/delete
	// registry/_/function_path

	// insight/
	// insight/_/function_path
	// ******************************************************************************************
	// All these previous methods could be authenticated and authorised (feature available later)
	// ******************************************************************************************

	if err := serve(ctx, &http.Server{Addr: listenAddr(), Handler: r}, app.Services.Sockets.Close); err != nil {
		log.Print(err)
	}
	// Stops the function instances: pods in particular outlive this process.
	if err := app.Close(); err != nil {
		log.Fatal(err)
	}
}

// drainTimeout is how long calls in progress may take to finish on shutdown. It
// leaves time to stop the instances within Kubernetes' 30s grace period.
const drainTimeout = 15 * time.Second

// serve runs srv until it fails or the process is told to stop (SIGTERM, ^C),
// then lets the calls in progress finish. hangUp ends the WebSockets meanwhile, which
// srv knows nothing about.
func serve(ctx context.Context, srv *http.Server, hangUp func(context.Context)) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	stop() // a second signal ends the process at once
	log.Print("shutting down")
	drain, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() { hangUp(drain); close(done) }()
	err := srv.Shutdown(drain)
	<-done
	return err
}

// note: v1.UsersList handles the `/api/v1/users` route
