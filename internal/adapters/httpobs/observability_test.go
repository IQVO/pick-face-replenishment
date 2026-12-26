package httpobs_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/httpobs"
)

func TestUseObservability_ExcludesProbes(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })

	var logs bytes.Buffer
	r := chi.NewRouter()
	httpobs.UseObservability(r, r, "svc", slog.New(slog.NewJSONHandler(&logs, nil)), middleware.Recoverer)
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	for _, p := range []string{"/healthz", "/readyz", "/things"} {
		r.Get(p, ok)
	}
	get := func(p string) { r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil)) }

	get("/healthz")
	get("/readyz")
	if len(rec.Ended()) != 0 || logs.Len() != 0 {
		t.Fatalf("probes observed: spans=%d logs=%s", len(rec.Ended()), logs.String())
	}
	get("/things")
	if len(rec.Ended()) != 1 || !strings.Contains(logs.String(), `"route":"/things"`) {
		t.Fatalf("spans=%d logs=%s", len(rec.Ended()), logs.String())
	}
}
