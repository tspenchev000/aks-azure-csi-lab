package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

// openRequestLog opens the file for appending, because pods on the same node
// share one file and a restarted container continues it.
func openRequestLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
}

// logRequests writes a "YYYY-MM-DD HH:mm <url>" line to out for every request
// except the Kubernetes probes.
func logRequests(next http.Handler, out io.Writer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/livez" && r.URL.Path != "/readyz" {
			// Each line is a single write, so concurrent requests do not mix.
			if _, err := fmt.Fprintf(out, "%s %s\n", time.Now().Format("2006-01-02 15:04"), r.URL.RequestURI()); err != nil {
				log.Printf("request log: %v", err)
			}
		}
		next.ServeHTTP(w, r)
	})
}
