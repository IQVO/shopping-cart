package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// The agent's router carries the standard HTTP chain: a server span per
// request, none for the probe.
func TestRouterTracesRequestsButNotTheProbe(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	h, _ := newTestAgent(t)
	get := func(path string) {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	get("/healthz")
	if n := len(rec.Ended()); n != 0 {
		t.Fatalf("the probe recorded %d spans", n)
	}
	get("/.well-known/agent-card.json")
	if n := len(rec.Ended()); n != 1 {
		t.Fatalf("spans = %d, want 1", n)
	}
}
