package kafka

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/IQVO/shopping-cart/internal/adapters/outbound/telemetry"
)

const dlqTestTraceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	previous, prop := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(previous); otel.SetTextMapPropagator(prop) })
	return rec
}

type spanDLQWriter struct{ err error }

func (w spanDLQWriter) WriteMessages(context.Context, ...kafkago.Message) error { return w.err }
func (w spanDLQWriter) Close() error                                            { return nil }

func TestDeadLetterPublishEmitsOneProducerSpanUnderTheOriginalTrace(t *testing.T) {
	for name, writeErr := range map[string]error{"ok": nil, "failed": errors.New("broker down")} {
		t.Run(name, func(t *testing.T) {
			rec := recordSpans(t)
			msg := kafkago.Message{Topic: "t.dlq", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(dlqTestTraceparent)}}}
			if err := writeDLQ(context.Background(), spanDLQWriter{writeErr}, msg); !errors.Is(err, writeErr) {
				t.Fatalf("writeDLQ = %v, want %v", err, writeErr)
			}
			spans := rec.Ended()
			if len(spans) != 1 {
				t.Fatalf("spans = %d, want 1", len(spans))
			}
			span := spans[0]
			if span.Name() != "kafka.publish t.dlq" || span.SpanKind() != trace.SpanKindProducer {
				t.Errorf("span = %s %v", span.Name(), span.SpanKind())
			}
			if span.Parent().SpanID().String() != "00f067aa0ba902b7" {
				t.Errorf("parent = %s", span.Parent().SpanID())
			}
			if (span.Status().Code == codes.Error) != (writeErr != nil) {
				t.Errorf("status = %v", span.Status())
			}
		})
	}
}

// The consume loop's line about a failed attempt carries that attempt's consumer
// span, although the loop itself runs outside it.
func TestConsumeFailureLogCarriesTheConsumerSpan(t *testing.T) {
	rec := recordSpans(t)
	c := &Consumer{Name: "probe", Topic: "t"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, span := otel.Tracer("test").Start(ctx, "attempt")
	failure := error(&spanError{err: errors.New("boom"), sc: span.SpanContext()})
	span.End()

	var buf bytes.Buffer
	logger := slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(&buf, nil)))
	loop := &consumeLoop{
		logger: logger, name: c.Name, maxAttempts: 1,
		handle:     func(context.Context, kafkago.Message) error { return failure },
		deadLetter: func(context.Context, kafkago.Message, error) error { return nil },
	}
	if err := loop.handleWithDeadLetter(ctx, RetryPolicy{}, nil, kafkago.Message{}); err != nil {
		t.Fatalf("handleWithDeadLetter: %v", err)
	}
	want := `"span_id":"` + span.SpanContext().SpanID().String() + `"`
	if !strings.Contains(buf.String(), want) {
		t.Fatalf("log = %s, want %s", buf.String(), want)
	}
	rec.Reset()

	// The wrapper comes from handleTraced itself and stays unwrappable.
	sentinel := errors.New("sentinel")
	if !errors.Is(&spanError{err: sentinel}, sentinel) {
		t.Error("spanError hides its cause")
	}
}
