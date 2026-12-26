package httpobs

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"
)

// UseObservability installs the fleet observability chain (ADR 0013, ADR 0018)
// on r, outermost first: RequestID, otelchi (the server span, named after the
// chi route pattern), the request-duration and active-request metrics,
// RequestLogger (inside the span, so its record carries trace_id and span_id),
// then recoverer. The probes /healthz and /readyz are kept out of spans,
// metrics and logs. Call it before registering routes, after telemetry.Setup.
func UseObservability(r chi.Router, routes chi.Routes, serviceName string, logger *slog.Logger, recoverer func(http.Handler) http.Handler) {
	cfg := otelchimetric.NewBaseConfig(serviceName)
	r.Use(
		middleware.RequestID,
		otelchi.Middleware(serviceName, otelchi.WithChiRoutes(routes),
			otelchi.WithFilter(func(r *http.Request) bool { return !isProbe(r) })),
		skipProbes(otelchimetric.NewServerRequestDuration(cfg)),
		skipProbes(otelchimetric.NewServerActiveRequests(cfg)),
		RequestLogger(logger),
		recoverer,
	)
}

func isProbe(r *http.Request) bool { return quietPaths[r.URL.Path] }

// skipProbes applies mw to every request except the probes.
func skipProbes(mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		wrapped := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isProbe(r) {
				next.ServeHTTP(w, r)
				return
			}
			wrapped.ServeHTTP(w, r)
		})
	}
}
