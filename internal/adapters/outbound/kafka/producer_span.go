package kafka

import (
	"context"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/pick-face-replenishment/internal/application/outbox"
)

const (
	tracerName        = "github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/kafka"
	traceparentHeader = "traceparent"
)

// startPublishSpans starts one producer span per message, parented to the
// trace context its outbox row stored, and points the message's traceparent at
// that span. A row that stored none keeps its headers as they are.
func startPublishSpans(ctx context.Context, msgs []outbox.Message, out []kafkago.Message) []trace.Span {
	propagator := otel.GetTextMapPropagator()
	spans := make([]trace.Span, len(msgs))
	for i, m := range msgs {
		carrier := propagation.MapCarrier{}
		for _, h := range m.Headers {
			carrier[h.Key] = h.Value
		}
		spanCtx, span := otel.Tracer(tracerName).Start(propagator.Extract(ctx, carrier), "kafka.publish "+m.Topic,
			trace.WithSpanKind(trace.SpanKindProducer),
			trace.WithAttributes(
				semconv.MessagingSystemKafka,
				semconv.MessagingDestinationName(m.Topic),
				semconv.MessagingOperationName("publish"),
				semconv.MessagingMessageID(m.EventID),
				semconv.CloudEventsEventType(m.EventType),
			))
		spans[i] = span
		if carrier[traceparentHeader] == "" {
			continue
		}
		injected := propagation.MapCarrier{}
		propagator.Inject(spanCtx, injected)
		for j := range out[i].Headers {
			if v, ok := injected[out[i].Headers[j].Key]; ok {
				out[i].Headers[j].Value = []byte(v)
			}
		}
	}
	return spans
}

func endPublishSpans(spans []trace.Span, err error) {
	for _, span := range spans {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "kafka write failed")
		}
		span.End()
	}
}
