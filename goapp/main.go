// Command goapp is a small web server with a handful of HTML pages.
package main

import (
	"cmp"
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
	// GOAPP_ENV is set in the deployment. It selects the Vault role and secret.
	env := flag.String("env", cmp.Or(os.Getenv("GOAPP_ENV"), "dev"), "environment: dev, uat or prod")
	flag.Parse()
	if !validEnv(*env) {
		log.Fatalf("unknown environment %q: use dev, uat or prod", *env)
	}

	s := newServer(*env)
	// Set in the deployment. Without it, /secrets says that Vault is not set up.
	if vaultAddr := os.Getenv("VAULT_ADDR"); vaultAddr != "" {
		s.vault = newVaultClient(vaultAddr, *env, os.Getenv("VAULT_JWT_FILE"))
	}
	// Set by the Helm chart. Without it, /stress is not found.
	if dir := os.Getenv("STRESS_DIR"); dir != "" {
		s.stress = newStressWriter(dir)
	}
	handler := s.routes()
	// For tests of the metrics and traces, such as "1ms-1000ms". Without it, nothing waits.
	if delay := os.Getenv("RESPONSE_DELAY"); delay != "" {
		lowest, highest, err := parseDelay(delay)
		if err != nil {
			log.Fatalf("RESPONSE_DELAY: %v", err)
		}
		log.Printf("every page waits %s to %s", lowest, highest)
		handler = delayRequests(handler, lowest, highest)
	}
	errc := make(chan error, 2)
	// Set in the deployment. Without it, nothing is measured. A port of its own, so that
	// the metrics aren't public with the pages.
	if metricsAddr := os.Getenv("METRICS_ADDR"); metricsAddr != "" {
		m := newMetrics()
		handler = m.measure(handler)
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", m)
		metricsSrv := &http.Server{Addr: metricsAddr, Handler: mux, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
		go func() { errc <- metricsSrv.ListenAndServe() }()
	}
	// Set by the Helm chart. Without it, requests are not logged.
	if path := os.Getenv("REQUEST_LOG"); path != "" {
		f, err := openRequestLog(path)
		if err != nil {
			log.Fatalf("request log: %v", err)
		}
		defer f.Close()
		handler = logRequests(handler, f)
	}

	// Set in the deployment. Without it, there are no traces.
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		stopTracing, err := startTracing(context.Background(), *env)
		if err != nil {
			log.Fatalf("tracing: %v", err)
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := stopTracing(ctx); err != nil {
				log.Printf("tracing: %v", err)
			}
		}()
		handler = traceRequests(handler)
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

	go func() { errc <- srv.ListenAndServe() }()
	log.Printf("starting server on http://%s, environment %s", *addr, *env)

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
