package kafka

import (
	"context"
	"slices"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const producerTracerName = "shopping-cart/outbound/kafka"

// startPublishSpan starts the producer span of msg and writes that span's trace
// context into msg's headers, replacing the one stored at outbox write time.
// The stored context is the span's parent.
func startPublishSpan(ctx context.Context, msg *kafkago.Message) trace.Span {
	carrier := propagation.MapCarrier{}
	for _, h := range msg.Headers {
		carrier[h.Key] = string(h.Value)
	}
	propagator := otel.GetTextMapPropagator()
	ctx, span := otel.Tracer(producerTracerName).Start(propagator.Extract(ctx, carrier),
		"kafka.publish "+msg.Topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(msg.Topic),
			semconv.MessagingOperationName("publish"),
		),
	)

	injected := propagation.MapCarrier{}
	propagator.Inject(ctx, injected)
	for key, value := range injected {
		if i := slices.IndexFunc(msg.Headers, func(h kafkago.Header) bool { return h.Key == key }); i >= 0 {
			msg.Headers[i].Value = []byte(value)
			continue
		}
		msg.Headers = append(msg.Headers, kafkago.Header{Key: key, Value: []byte(value)})
	}
	return span
}
