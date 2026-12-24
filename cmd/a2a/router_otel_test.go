package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	inbounda2a "github.com/claudioed/pick-face-replenishment/internal/adapters/inbound/a2a"
)

// TestRouterEmitsTheStandardHTTPServerMetrics proves the Tier 1 duration
// histogram (ADR 0013) is emitted for a request to this binary's router, with
// the chi route pattern as http.route.
func TestRouterEmitsTheStandardHTTPServerMetrics(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })

	h := newRouter(inbounda2a.Handler(inbounda2a.NewExecutor(inbounda2a.Deps{})), inbounda2a.Card(inbounda2a.Config{AgentURL: testAgentURL, Version: "test"}), "pick-face-replenishment-a2a")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz = %d", rec.Code)
	}

	// /healthz passes through the duration middleware unrecorded (probe
	// noise), so exercise a real route to see the standard metrics.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/agent-card.json", nil))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var routes []string
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "http.server.request.duration" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("http.server.request.duration is a %T, want a float64 Histogram", m.Data)
			}
			for _, dp := range hist.DataPoints {
				route, _ := dp.Attributes.Value("http.route")
				routes = append(routes, route.AsString())
			}
		}
	}
	if len(routes) != 1 || routes[0] != "/.well-known/agent-card.json" {
		t.Fatalf("http.server.request.duration routes = %v, want [/.well-known/agent-card.json]", routes)
	}
}
