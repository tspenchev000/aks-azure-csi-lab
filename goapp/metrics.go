package main

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Upper bounds in seconds, the ones OpenTelemetry recommends for HTTP requests.
var durationBuckets = [...]float64{0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10}

// requestKey has only values from a small fixed set, because every combination
// is a time series in Prometheus. The URL itself must never be in it.
type requestKey struct {
	method, route string
	code          int
}

type histogram struct {
	buckets [len(durationBuckets) + 1]uint64 // the last one has no upper bound
	sum     float64
}

// metrics counts requests and serves the counts in the Prometheus text format.
// The names are those of OpenTelemetry, so dashboards survive a move to its SDK.
type metrics struct {
	started time.Time

	mu       sync.Mutex
	requests map[requestKey]*histogram
}

func newMetrics() *metrics {
	return &metrics{started: time.Now(), requests: map[requestKey]*histogram{}}
}

// codeRecorder remembers the status code of a response.
type codeRecorder struct {
	http.ResponseWriter
	code int
}

func (c *codeRecorder) WriteHeader(code int) {
	if c.code == 0 {
		c.code = code
	}
	c.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the original writer.
func (c *codeRecorder) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// measure records every request except the Kubernetes probes. next must be the
// mux, or pass its request on unchanged, because the mux sets r.Pattern.
func (m *metrics) measure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/livez" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		rec := &codeRecorder{ResponseWriter: w}
		start := time.Now()
		next.ServeHTTP(rec, r)
		m.observe(requestKey{methodLabel(r.Method), routeLabel(r.Pattern), cmp.Or(rec.code, http.StatusOK)}, time.Since(start))
	})
}

func (m *metrics) observe(key requestKey, d time.Duration) {
	seconds := d.Seconds()
	i, _ := slices.BinarySearch(durationBuckets[:], seconds)
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.requests[key]
	if h == nil {
		h = &histogram{}
		m.requests[key] = h
	}
	h.buckets[i]++
	h.sum += seconds
}

// methodLabel keeps made-up methods from creating time series.
func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
		return method
	}
	return "_OTHER"
}

// routeLabel turns a mux pattern such as "GET /notes" into its path.
func routeLabel(pattern string) string {
	_, path, _ := strings.Cut(pattern, " ")
	switch path {
	case "/{$}":
		return "/"
	case "/": // catches everything without a page
		return "not found"
	case "": // refused before it reached a page
		return "none"
	}
	return path
}

// ServeHTTP answers Prometheus.
func (m *metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	m.write(&buf)
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	buf.WriteTo(w)
}

func (m *metrics) write(out io.Writer) {
	const name = "http_server_request_duration_seconds"
	fmt.Fprintf(out, "# HELP %s Duration of HTTP requests, without the Kubernetes probes.\n# TYPE %[1]s histogram\n", name)
	m.mu.Lock()
	keys := slices.SortedFunc(maps.Keys(m.requests), func(a, b requestKey) int {
		return cmp.Or(cmp.Compare(a.route, b.route), cmp.Compare(a.method, b.method), cmp.Compare(a.code, b.code))
	})
	for _, k := range keys {
		h := m.requests[k]
		labels := fmt.Sprintf(`http_request_method="%s",http_route="%s",http_response_status_code="%d"`, k.method, k.route, k.code)
		var count uint64
		for i, n := range h.buckets {
			count += n
			le := "+Inf"
			if i < len(durationBuckets) {
				le = strconv.FormatFloat(durationBuckets[i], 'g', -1, 64)
			}
			fmt.Fprintf(out, "%s_bucket{%s,le=\"%s\"} %d\n", name, labels, le, count)
		}
		fmt.Fprintf(out, "%s_sum{%s} %g\n%[1]s_count{%[2]s} %[4]d\n", name, labels, h.sum, count)
	}
	m.mu.Unlock()

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	gauge := func(name, help string, value float64) {
		fmt.Fprintf(out, "# HELP %s %s\n# TYPE %[1]s gauge\n%[1]s %[3]s\n", name, help, strconv.FormatFloat(value, 'g', -1, 64))
	}
	gauge("go_goroutines", "Number of goroutines.", float64(runtime.NumGoroutine()))
	gauge("go_memstats_heap_alloc_bytes", "Bytes of allocated heap objects.", float64(mem.HeapAlloc))
	gauge("process_start_time_seconds", "Start time as a Unix timestamp.", float64(m.started.Unix()))
}
