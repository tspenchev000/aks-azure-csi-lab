package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTraces(t *testing.T) {
	spans := tracetest.NewInMemoryExporter()
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(old) })

	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("pod-jwt"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServer("dev")
	s.vault = newVaultClient(fakeVault(t).URL, "dev", token)
	m := newMetrics()
	h := traceRequests(m.measure(s.routes()))

	get(h, "/livez")
	if n := len(spans.GetSpans()); n != 0 {
		t.Fatalf("a probe made %d spans", n)
	}

	get(h, "/secrets")
	got := spans.GetSpans()
	var names []string
	for _, sp := range got {
		names = append(names, sp.Name)
		if sp.SpanContext.TraceID() != got[0].SpanContext.TraceID() {
			t.Error("the spans are not in one trace")
		}
	}
	// The outer span ends last.
	if want := "POST /v1/auth/jwt/login, GET /v1/secret/data/dev, GET /secrets"; strings.Join(names, ", ") != want {
		t.Errorf("spans = %q, want %q", names, want)
	}
	for _, secret := range []string{"pod-jwt", "dev_user", "t1"} {
		for _, sp := range got {
			for _, a := range sp.Attributes {
				if strings.Contains(a.Value.Emit(), secret) {
					t.Errorf("%s contains %q in %s", sp.Name, secret, a.Key)
				}
			}
		}
	}
	// The metrics still see the route through the tracing layer.
	if body := get(m, "/metrics").Body.String(); !strings.Contains(body, `http_route="/secrets"`) {
		t.Error("the metrics have no route")
	}

	for path, want := range map[string]string{"/": "GET /", "/missing": "GET not found"} {
		spans.Reset()
		get(h, path)
		if name := spans.GetSpans()[0].Name; name != want {
			t.Errorf("%s is called %q, want %q", path, name, want)
		}
	}

	spans.Reset()
	s.vault = newVaultClient("http://127.0.0.1:1", "dev", token)
	get(h, "/secrets")
	got = spans.GetSpans()
	if got[len(got)-1].Status.Code != codes.Error {
		t.Error("a 502 is not marked as an error")
	}
}
