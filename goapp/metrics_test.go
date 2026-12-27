package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetrics(t *testing.T) {
	m := newMetrics()
	h := m.measure(newServer("dev").routes())
	get(h, "/")
	get(h, "/notes?a=1")
	get(h, "/notes?a=2")
	get(h, "/missing/1")
	get(h, "/missing/2")
	get(h, "/livez")
	postNote(h, "hi", "")
	postNote(h, "hi", "https://evil.example")
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("BREW", "/", nil))

	body := get(m, "/metrics").Body.String()
	for _, want := range []string{
		`_count{http_request_method="GET",http_route="/",http_response_status_code="200"} 1`,
		`_count{http_request_method="GET",http_route="/notes",http_response_status_code="200"} 2`,
		`_count{http_request_method="GET",http_route="not found",http_response_status_code="404"} 2`,
		`_count{http_request_method="POST",http_route="/notes",http_response_status_code="303"} 1`,
		`_count{http_request_method="POST",http_route="none",http_response_status_code="403"} 1`,
		`http_request_method="_OTHER"`,
		"\ngo_goroutines ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in:\n%s", want, body)
		}
	}
	for _, unwanted := range []string{"livez", "missing", "BREW"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("%q must not be in the metrics", unwanted)
		}
	}
}

func TestHistogramIsCumulative(t *testing.T) {
	m := newMetrics()
	key := requestKey{"GET", "/", 200}
	for _, d := range []time.Duration{5 * time.Millisecond, 200 * time.Millisecond, time.Minute} {
		m.observe(key, d)
	}
	body := get(m, "/metrics").Body.String()
	for _, want := range []string{`le="0.005"} 1`, `le="0.1"} 1`, `le="0.25"} 2`, `le="10"} 2`, `le="+Inf"} 3`, `_sum{http_request_method="GET",http_route="/",http_response_status_code="200"} 60.205`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in:\n%s", want, body)
		}
	}
}
