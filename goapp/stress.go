package main

import (
	"fmt"
	"io"
	"log"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Defaults and limits of a stress run, changed per run with ?count=, ?min= and ?max=.
const (
	stressCount    = 1000
	stressMinDelay = 500 * time.Millisecond
	stressMaxDelay = time.Second
	stressMaxCount = 1_000_000
	stressMaxWait  = time.Minute
)

// stressWriter writes numbered lines, either to a file of its own in a shared
// directory or to standard output. Each pod writes only its own file, because
// appends from several NFS clients to one file overwrite each other. Merge the
// files to read them.
type stressWriter struct {
	path string    // file to append to; empty means standard output
	out  io.Writer // standard output, replaced in tests
	host string    // the pod name, which tells the files and lines apart

	mu      sync.Mutex
	run     stressRun // the current or last run
	written int
	running bool
	wg      sync.WaitGroup // lets tests wait for a run to finish
}

type stressRun struct {
	id       string
	count    int
	minDelay time.Duration
	maxDelay time.Duration
}

func newStressWriter(dir string) *stressWriter {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	return &stressWriter{path: filepath.Join(dir, "stress-"+host+".log"), host: host}
}

// newStdoutStressWriter writes JSON lines to standard output, where Kubernetes
// collects them and a log agent can send them on.
func newStdoutStressWriter() *stressWriter {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	return &stressWriter{out: os.Stdout, host: host}
}

// dest names where the lines go, for messages.
func (sw *stressWriter) dest() string {
	if sw.path == "" {
		return "standard output"
	}
	return sw.path
}

// parseStressRun reads the run settings from the query string.
func parseStressRun(r *http.Request) (stressRun, error) {
	run := stressRun{count: stressCount, minDelay: stressMinDelay, maxDelay: stressMaxDelay}
	q := r.URL.Query()
	if v := q.Get("count"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > stressMaxCount {
			return run, fmt.Errorf("count must be a number from 1 to %d", stressMaxCount)
		}
		run.count = n
	}
	for _, p := range []struct {
		name string
		dst  *time.Duration
	}{{"min", &run.minDelay}, {"max", &run.maxDelay}} {
		if v := q.Get(p.name); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 || d > stressMaxWait {
				return run, fmt.Errorf("%s must be a duration from 0 to %v, such as 10ms", p.name, stressMaxWait)
			}
			*p.dst = d
		}
	}
	// Only one of them given: a fixed delay.
	switch {
	case q.Has("min") && !q.Has("max"):
		run.maxDelay = run.minDelay
	case q.Has("max") && !q.Has("min"):
		run.minDelay = run.maxDelay
	}
	if run.maxDelay < run.minDelay {
		return run, fmt.Errorf("max must not be less than min")
	}
	return run, nil
}

// start begins a run in the background. If one is already running, it returns
// that run and false.
func (sw *stressWriter) start(run stressRun) (stressRun, bool) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.running {
		return sw.run, false
	}
	run.id = time.Now().UTC().Format("20060102T150405")
	sw.run = run
	sw.written = 0
	sw.running = true
	sw.wg.Add(1)
	go sw.write(run)
	return run, true
}

func (sw *stressWriter) write(run stressRun) {
	defer sw.wg.Done()
	defer func() {
		sw.mu.Lock()
		sw.running = false
		sw.mu.Unlock()
	}()

	// To standard output as JSON, which log stores can query by field:
	// {"time":"...","level":"INFO","msg":"stress","pod":"...","run":"...","seq":1,"count":1000}
	var jsonOut *slog.Logger
	var f *os.File
	if sw.path == "" {
		jsonOut = slog.New(slog.NewJSONHandler(sw.out, nil))
	} else {
		var err error
		f, err = os.OpenFile(sw.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			log.Printf("stress: %v", err)
			return
		}
		defer f.Close()
	}

	log.Printf("stress: run %s writing %d lines to %s every %v to %v", run.id, run.count, sw.dest(), run.minDelay, run.maxDelay)
	width := len(strconv.Itoa(run.count))
	for i := 1; i <= run.count; i++ {
		if d := run.minDelay + rand.N(run.maxDelay-run.minDelay+1); d > 0 {
			time.Sleep(d)
		}
		if jsonOut != nil {
			// One write per line, as for the file.
			jsonOut.Info("stress", "pod", sw.host, "run", run.id, "seq", i, "count", run.count)
			sw.mu.Lock()
			sw.written = i
			sw.mu.Unlock()
			continue
		}
		// One write per line, which the kernel sends to the share in batches.
		line := fmt.Sprintf("%s %s run=%s seq=%0*d/%d\n", time.Now().UTC().Format(time.RFC3339Nano), sw.host, run.id, width, i, run.count)
		if _, err := f.WriteString(line); err != nil {
			log.Printf("stress: run %s stopped at line %d: %v", run.id, i, err)
			return
		}
		sw.mu.Lock()
		sw.written = i
		sw.mu.Unlock()
	}
	log.Printf("stress: run %s done", run.id)
}

// handleStress starts a run of sw, or reports the one in progress.
func (s *server) handleStress(w http.ResponseWriter, r *http.Request, sw *stressWriter) {
	if sw == nil {
		s.render(w, r, http.StatusNotFound, "notfound", "Page not found", nil)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	run, err := parseStressRun(r)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintln(w, err)
		return
	}
	run, ok := sw.start(run)
	if !ok {
		sw.mu.Lock()
		written := sw.written
		sw.mu.Unlock()
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintf(w, "%s: run %s is still running, %d of %d lines written to %s\n", sw.host, run.id, written, run.count, sw.dest())
		return
	}
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprintf(w, "%s: started run %s, writing %d lines to %s every %v to %v\n", sw.host, run.id, run.count, sw.dest(), run.minDelay, run.maxDelay)
}
