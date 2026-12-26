package kafka_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	outboundkafka "github.com/IQVO/shopping-cart/internal/adapters/outbound/kafka"
	"github.com/IQVO/shopping-cart/internal/application/outbox"
)

type capturingWriter struct {
	err  error
	msgs []kafkago.Message
}

func (w *capturingWriter) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	w.msgs = append(w.msgs, msgs...)
	return w.err
}

// Every published message gets one producer span, a child of the context stored
// with its outbox row, and carries that span's context to the consumer.
func TestSinkEmitsOneProducerSpanPerMessage(t *testing.T) {
	const stored = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for name, writeErr := range map[string]error{"published": nil, "failed": errors.New("broker down")} {
		t.Run(name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			previous, prop := otel.GetTracerProvider(), otel.GetTextMapPropagator()
			otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
			otel.SetTextMapPropagator(propagation.TraceContext{})
			t.Cleanup(func() { otel.SetTracerProvider(previous); otel.SetTextMapPropagator(prop) })

			w := &capturingWriter{err: writeErr}
			msg := outbox.Message{Topic: "t", Headers: []outbox.Header{{Key: "traceparent", Value: stored}}}
			if err := (outboundkafka.Sink{W: w}).Send(context.Background(), msg, msg); !errors.Is(err, writeErr) {
				t.Fatalf("Send = %v, want %v", err, writeErr)
			}

			spans := rec.Ended()
			if len(spans) != 2 {
				t.Fatalf("spans = %d, want 2", len(spans))
			}
			for i, span := range spans {
				assertPublishSpan(t, span, w.msgs[i], writeErr != nil)
			}
		})
	}
}

func assertPublishSpan(t *testing.T, span sdktrace.ReadOnlySpan, msg kafkago.Message, failed bool) {
	t.Helper()
	if span.Name() != "kafka.publish t" || span.SpanKind() != trace.SpanKindProducer {
		t.Errorf("span = %s %v", span.Name(), span.SpanKind())
	}
	if span.Parent().SpanID().String() != "00f067aa0ba902b7" {
		t.Errorf("parent = %s", span.Parent().SpanID())
	}
	if (span.Status().Code == codes.Error) != failed {
		t.Errorf("status = %v", span.Status())
	}
	if len(msg.Headers) != 1 || !strings.Contains(string(msg.Headers[0].Value), span.SpanContext().SpanID().String()) {
		t.Errorf("headers = %v, want the producer span's traceparent", msg.Headers)
	}
}
