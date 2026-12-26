package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	ce "github.com/cloudevents/sdk-go/v2/event"
	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

type dlqCapture struct{ sent []kafkago.Message }

func (w *dlqCapture) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	w.sent = append(w.sent, msgs...)
	return nil
}
func (w *dlqCapture) Close() error { return nil }

func TestConsumeAndDeadLetterSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})

	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	w := &dlqCapture{}
	msg := kafkago.Message{Topic: "t", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(parent)}}}
	loop := consumeLoop{
		logger: slog.New(slog.DiscardHandler), name: "test", maxAttempts: 1,
		handle: func(context.Context, kafkago.Message) error { return errors.New("boom") },
		deadLetter: func(ctx context.Context, m kafkago.Message, cause error) error {
			return publishDeadLetter(ctx, w, "t.dlq", m, cause)
		},
	}
	if err := loop.process(context.Background(), loop.retry.withDefaults(), sleepCtx, msg); err != nil {
		t.Fatal(err)
	}
	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	publish, consume := spans[0], spans[1]
	if consume.SpanKind() != trace.SpanKindConsumer || consume.Status().Code != codes.Error ||
		consume.Parent().SpanID().String() != "00f067aa0ba902b7" {
		t.Errorf("consume span = %v %v parent %s", consume.SpanKind(), consume.Status(), consume.Parent().SpanID())
	}
	if publish.SpanKind() != trace.SpanKindProducer || publish.Parent().SpanID() != consume.SpanContext().SpanID() {
		t.Errorf("publish span = %v", publish.SpanKind())
	}
	var traceparents []string
	for _, h := range w.sent[0].Headers {
		if h.Key == "traceparent" {
			traceparents = append(traceparents, string(h.Value))
		}
	}
	if len(traceparents) != 1 || !strings.Contains(traceparents[0], publish.SpanContext().SpanID().String()) {
		t.Errorf("dead letter traceparents = %v", traceparents)
	}
}

func TestDecodeFailuresQuoteNoPayload(t *testing.T) {
	type payload struct {
		Quantity int64 `json:"quantity"`
	}
	for _, data := range []string{`{"quantity":"SECRET"}`, `{"quantity":99999999999999999999}`, `{"quantity":SECRET`, `"SECRET"`} {
		e := ce.New()
		if err := e.SetData("application/json", []byte(data)); err != nil {
			t.Fatal(err)
		}
		_, err := decodeData[payload](e)
		if !errors.Is(err, errBadPayload) {
			t.Fatalf("%s: err = %v", data, err)
		}
		if got := sanitizeErr(err); strings.Contains(got, "SECRET") || strings.Contains(got, "9999") {
			t.Errorf("%s: quotes the payload: %s", data, got)
		}
	}
	quoted := fmt.Errorf("apply: %w", &pgQuoteError{})
	if got := sanitizeErr(quoted); strings.Contains(got, "SECRET") || !strings.Contains(got, "22P02") {
		t.Errorf("postgres reason = %s", got)
	}
}

type pgQuoteError struct{}

func (*pgQuoteError) Error() string    { return `invalid input syntax: "SECRET"` }
func (*pgQuoteError) SQLState() string { return "22P02" }
