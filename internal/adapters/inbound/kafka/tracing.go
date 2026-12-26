package kafka

import (
	"context"
	"errors"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/claudioed/pick-face-replenishment/internal/adapters/inbound/kafka"

// startConsumeSpan starts the consumer span of msg, parented to the producer's
// trace context in its headers. The caller ends it.
func startConsumeSpan(ctx context.Context, msg kafkago.Message) (context.Context, trace.Span) {
	carrier := propagation.MapCarrier{}
	for _, h := range msg.Headers {
		carrier[h.Key] = string(h.Value)
	}
	return otel.Tracer(tracerName).Start(otel.GetTextMapPropagator().Extract(ctx, carrier), "kafka.consume "+msg.Topic,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(msg.Topic),
			semconv.MessagingOperationName("process"),
		))
}

// failSpan records err on the span of ctx by its value-free description.
func failSpan(ctx context.Context, err error) {
	span, reason := trace.SpanFromContext(ctx), sanitizeErr(err)
	span.RecordError(errors.New(reason))
	span.SetStatus(codes.Error, reason)
}

// startDeadLetterSpan starts the producer span of a dead-letter publish and
// returns headers with the trace context pointing at it.
func startDeadLetterSpan(ctx context.Context, topic string, headers []kafkago.Header) (context.Context, trace.Span, []kafkago.Header) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "kafka.publish "+topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(topic),
			semconv.MessagingOperationName("publish"),
		))
	injected := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, injected)
	out := make([]kafkago.Header, 0, len(headers)+len(injected))
	for _, h := range headers {
		if _, replaced := injected[h.Key]; !replaced {
			out = append(out, h)
		}
	}
	for _, key := range injected.Keys() {
		out = append(out, kafkago.Header{Key: key, Value: []byte(injected[key])})
	}
	return ctx, span, out
}
