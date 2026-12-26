package a2a

import (
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// A skill run is one span; a problem answer is recorded on it (the status turns
// Error only for a 5xx), and a client-chosen unknown skill id never names one.
func TestSkillSpanRecordsProblems(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	w := newWire(t, newFixture(t).deps())
	w.skill(t, skillGetCart, map[string]any{"cartId": "missing"})
	w.skill(t, "attacker-chosen", map[string]any{})

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	if spans[0].Name() != "a2a.skill get_cart" || len(spans[0].Events()) != 1 || spans[0].Status().Code == codes.Error {
		t.Errorf("span = %s %v events=%d", spans[0].Name(), spans[0].Status(), len(spans[0].Events()))
	}
}
