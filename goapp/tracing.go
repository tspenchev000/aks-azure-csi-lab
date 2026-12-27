package main

import (
	"context"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// startTracing sends a trace of every request to the collector named by the
// standard variables OTEL_EXPORTER_OTLP_ENDPOINT and OTEL_RESOURCE_ATTRIBUTES.
// It works in the background: requests don't wait for it, and don't fail when
// the collector is away. The returned function sends what is still waiting.
func startTracing(ctx context.Context, env string) (func(context.Context) error, error) {
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	res, err := resource.New(ctx,
		resource.WithTelemetrySDK(),
		resource.WithAttributes(
			attribute.String("service.name", "goapp"),
			attribute.String("deployment.environment.name", env),
		),
		resource.WithFromEnv(), // last, so that the deployment can replace the values above
	)
	if err != nil {
		return nil, err
	}
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(res))
	otel.SetTracerProvider(provider)
	// No propagator is set, so trace headers from the internet are ignored.
	return provider.Shutdown, nil
}

// traceRequests makes a span for every request except the Kubernetes probes.
// Without startTracing it does nothing.
func traceRequests(next http.Handler) http.Handler {
	return otelhttp.NewHandler(next, "request",
		otelhttp.WithFilter(func(r *http.Request) bool {
			return r.URL.Path != "/livez" && r.URL.Path != "/readyz"
		}),
		// The same page names as in the metrics. Called again when the mux has found the route.
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return methodLabel(r.Method) + " " + routeLabel(r.Pattern)
		}))
}

// traceCalls makes a span for every request that a client sends. Headers and
// bodies, where the credentials are, are not part of it.
func traceCalls(next http.RoundTripper) http.RoundTripper {
	return otelhttp.NewTransport(next, otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
		return r.Method + " " + r.URL.Path
	}))
}

// traceID returns the ID to look up in Grafana, or "none".
func traceID(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		return sc.TraceID().String()
	}
	return "none"
}
