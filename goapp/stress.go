package main

import (
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"sync"
	"time"
)

// stressWriter appends numbered lines to one file shared by every replica,
// to test whether concurrent appends over NFS lose or mix up lines.
type stressWriter struct {
	path     string
	host     string // the pod name, which tells the replicas apart in the file
	count    int
	minDelay time.Duration
	maxDelay time.Duration

	mu      sync.Mutex
	run     string // ID of the current or last run
	written int
	running bool
	wg      sync.WaitGroup // lets tests wait for a run to finish
}

func newStressWriter(path string) *stressWriter {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	return &stressWriter{path: path, host: host, count: 1000, minDelay: 500 * time.Millisecond, maxDelay: time.Second}
}

// start begins a run in the background. It returns false if one is already running.
func (sw *stressWriter) start() (run string, ok bool) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.running {
		return sw.run, false
	}
	sw.run = time.Now().UTC().Format("20060102T150405")
	sw.written = 0
	sw.running = true
	sw.wg.Add(1)
	go sw.write(sw.run)
	return sw.run, true
}

func (sw *stressWriter) write(run string) {
	defer sw.wg.Done()
	defer func() {
		sw.mu.Lock()
		sw.running = false
		sw.mu.Unlock()
	}()

	f, err := os.OpenFile(sw.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("stress: %v", err)
		return
	}
	defer f.Close()

	log.Printf("stress: run %s writing %d lines to %s", run, sw.count, sw.path)
	for i := 1; i <= sw.count; i++ {
		time.Sleep(sw.minDelay + rand.N(sw.maxDelay-sw.minDelay+1))
		// One write per line, as the request log does.
		line := fmt.Sprintf("%s %s run=%s seq=%04d/%d\n", time.Now().UTC().Format(time.RFC3339Nano), sw.host, run, i, sw.count)
		if _, err := f.WriteString(line); err != nil {
			log.Printf("stress: run %s stopped at line %d: %v", run, i, err)
			return
		}
		sw.mu.Lock()
		sw.written = i
		sw.mu.Unlock()
	}
	log.Printf("stress: run %s done", run)
}

// handleStress starts a run, or reports the one in progress.
func (s *server) handleStress(w http.ResponseWriter, r *http.Request) {
	if s.stress == nil {
		s.render(w, r, http.StatusNotFound, "notfound", "Page not found", nil)
		return
	}
	sw := s.stress
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	run, ok := sw.start()
	if !ok {
		sw.mu.Lock()
		written := sw.written
		sw.mu.Unlock()
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintf(w, "%s: run %s is still running, %d of %d lines written to %s\n", sw.host, run, written, sw.count, sw.path)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprintf(w, "%s: started run %s, writing %d lines to %s every %v to %v\n", sw.host, run, sw.count, sw.path, sw.minDelay, sw.maxDelay)
}
