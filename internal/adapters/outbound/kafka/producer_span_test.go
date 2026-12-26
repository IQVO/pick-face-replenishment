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
	"go.opentelemetry.io/otel/trace/noop"

	outboundkafka "github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/kafka"
	"github.com/claudioed/pick-face-replenishment/internal/application/outbox"
)

type captureWriter struct {
	sent []kafkago.Message
	err  error
}

func (w *captureWriter) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	w.sent = append(w.sent, msgs...)
	return w.err
}

func TestRelaySinkProducerSpan(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})

	const stored = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	w := &captureWriter{err: errors.New("broker down")}
	err := outboundkafka.NewRelaySinkWithWriter(w).Send(context.Background(),
		outbox.Message{Topic: "t", EventID: "e1", Headers: []outbox.Header{{Key: "traceparent", Value: stored}}},
		outbox.Message{Topic: "t", EventID: "e2"})
	if err == nil {
		t.Fatal("want the write error")
	}
	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	for _, s := range spans {
		if s.SpanKind() != trace.SpanKindProducer || s.Name() != "kafka.publish t" || s.Status().Code != codes.Error {
			t.Errorf("span = %s %v %v", s.Name(), s.SpanKind(), s.Status())
		}
	}
	got := string(w.sent[0].Headers[0].Value)
	if spans[0].Parent().SpanID().String() != "00f067aa0ba902b7" || !strings.Contains(got, spans[0].SpanContext().SpanID().String()) {
		t.Errorf("parent = %s, sent traceparent = %s", spans[0].Parent().SpanID(), got)
	}
	if len(w.sent[1].Headers) != 0 {
		t.Errorf("a row without trace context gained headers: %v", w.sent[1].Headers)
	}
}
