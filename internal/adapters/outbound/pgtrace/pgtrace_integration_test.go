//go:build integration

package pgtrace_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/postgres"
	"github.com/claudioed/pick-face-replenishment/internal/testing/pgtest"
)

// Queries are spanned with their statement, never with a bound value nor with
// the server's error text, which quotes the value it refused.
func TestPoolSpansCarryNoValues(t *testing.T) {
	url := pgtest.URL(t)
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })

	pool, err := postgres.NewPool(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx, parent := otel.Tracer("test").Start(context.Background(), "parent")
	defer parent.End()

	const secret = "value-that-must-not-leak"
	var n int
	err = pool.QueryRow(ctx, "SELECT $1::text::int", secret).Scan(&n)
	if err == nil || !strings.Contains(err.Error(), secret) {
		t.Fatalf("want a server error quoting the value, got %v", err)
	}

	var sawStatement, sawState bool
	for _, s := range rec.Ended() {
		dump := s.Name() + s.Status().Description + fmt.Sprint(s.Attributes(), s.Events())
		if strings.Contains(dump, secret) {
			t.Errorf("span %q carries the value: %s", s.Name(), dump)
		}
		sawStatement = sawStatement || strings.Contains(dump, "SELECT $1::text::int")
		sawState = sawState || strings.Contains(dump, "22P02")
	}
	if !sawStatement || !sawState {
		t.Fatalf("statement=%v sqlstate=%v", sawStatement, sawState)
	}
}
