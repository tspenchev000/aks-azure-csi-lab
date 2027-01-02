package main

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestParseDelay(t *testing.T) {
	lowest, highest, err := parseDelay("1ms-1000ms")
	if err != nil || lowest != time.Millisecond || highest != time.Second {
		t.Errorf("got %v, %v, %v", lowest, highest, err)
	}
	for _, bad := range []string{"", "5ms", "1-2", "9ms-1ms", "-1ms-5ms", "1ms-1m"} {
		if _, _, err := parseDelay(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestDelay(t *testing.T) {
	// The clock in the bubble is not real, so the test doesn't wait.
	synctest.Test(t, func(t *testing.T) {
		h := delayRequests(newServer("dev").routes(), time.Millisecond, time.Second)
		took := func(path string) time.Duration {
			start := time.Now()
			get(h, path)
			return time.Since(start)
		}
		for _, path := range []string{"/livez", "/readyz", "/static/style.css"} {
			if d := took(path); d != 0 {
				t.Errorf("%s waited %s", path, d)
			}
		}
		shortest, longest := time.Hour, time.Duration(0)
		for range 1000 {
			d := took("/about")
			shortest, longest = min(shortest, d), max(longest, d)
		}
		if shortest < time.Millisecond || longest > time.Second {
			t.Errorf("waited %s to %s", shortest, longest)
		}
		if shortest > 100*time.Millisecond || longest < 900*time.Millisecond {
			t.Errorf("%s to %s is not spread over the range", shortest, longest)
		}
	})
}

func TestDelayIsMeasured(t *testing.T) {
	spans := tracetest.NewInMemoryExporter()
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(old) })

	m := newMetrics()
	h := traceRequests(m.measure(delayRequests(newServer("dev").routes(), 20*time.Millisecond, 20*time.Millisecond)))
	get(h, "/about")

	got := spans.GetSpans()
	if len(got) != 2 || got[0].Name != "random delay" || got[1].Name != "GET /about" {
		t.Fatalf("spans = %v", got)
	}
	if got[0].Parent.SpanID() != got[1].SpanContext.SpanID() {
		t.Error("the delay is not part of the request")
	}
	body := get(m, "/metrics").Body.String()
	if !strings.Contains(body, `http_route="/about",http_response_status_code="200",le="0.01"} 0`) {
		t.Errorf("the delay is not in the metrics:\n%s", body)
	}
}
