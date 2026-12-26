package http

import (
	"log/slog"

	"github.com/go-chi/chi/v5"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/httpobs"
)

// Names of the server spans and HTTP metrics when the composition root passes
// none: the api router and the reports router are two different services.
const (
	DefaultServiceName        = "pick-face-replenishment"
	DefaultReportsServiceName = "pick-face-replenishment-reports"
)

// useObservability installs the shared chain (httpobs) with this adapter's
// problem-shaped panic recoverer.
func useObservability(r *chi.Mux, serviceName string, logger *slog.Logger) {
	httpobs.UseObservability(r, r, serviceName, logger, recoverPanic)
}

// orDefault returns name, or fallback when name is empty.
func orDefault(name, fallback string) string {
	if name != "" {
		return name
	}
	return fallback
}
