package deliverypromise_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/IQVO/shopping-cart/internal/adapters/outbound/deliverypromise"
	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// The quote call records a client span and propagates it, so
// delivery-promise's server span joins this trace.
func TestQuoteCallIsTraced(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous, prop := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(previous); otel.SetTextMapPropagator(prop) })

	var traceparent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceparent = r.Header.Get("traceparent")
		_, _ = w.Write([]byte(`{"offers":[],"unavailable":[]}`))
	}))
	t.Cleanup(srv.Close)

	ctx, parent := otel.Tracer("test").Start(context.Background(), "parent")
	gateway := deliverypromise.New(srv.URL, &http.Client{}, nil)
	if _, err := gateway.Quote(ctx, "key-1", "787", []cart.Line{{CatalogItemID: "sku-1", Quantity: 1}}); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	parent.End()

	var client sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.SpanKind() == trace.SpanKindClient {
			client = s
		}
	}
	if client == nil {
		t.Fatal("no client span recorded")
	}
	if client.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Error("client span is not a child of the caller's span")
	}
	if !strings.Contains(traceparent, client.SpanContext().SpanID().String()) {
		t.Errorf("traceparent = %q, want the client span's id", traceparent)
	}
}
