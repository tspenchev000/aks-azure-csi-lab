// Command goapp is a small web server with a handful of HTML pages.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	addr := flag.String("addr", "localhost:8080", "address to listen on")
	flag.Parse()

	s := newServer()
	// Set by the Helm chart. Without it, /stress is not found.
	if path := os.Getenv("STRESS_LOG"); path != "" {
		s.stress = newStressWriter(path)
	}
	handler := s.routes()
	// Set by the Helm chart. Without it, requests are not logged.
	if path := os.Getenv("REQUEST_LOG"); path != "" {
		f, err := openRequestLog(path)
		if err != nil {
			log.Fatalf("request log: %v", err)
		}
		defer f.Close()
		handler = logRequests(handler, f)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Printf("starting server on http://%s", *addr)

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	case <-ctx.Done():
		log.Print("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}
}
