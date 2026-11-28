package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/pick-face-replenishment/internal/application/ports"
	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
	"github.com/claudioed/pick-face-replenishment/internal/domain/shared"
)

// DemandConsumer names the demand consumer's claims in
// ports.ProcessedEvents. It is not a Kafka consumer group id.
const DemandConsumer = "pick-face-replenishment-demand"

// DemandFact is a decoded SiteSkuDemandChanged payload (order-management's
// ADR 0035 shape, restated here, never imported): one source order line's
// demand at a site, ACTIVE or REMOVED. AsOf is the CloudEvents `time` of the
// fact — the timestamp the demand history derives its rate from.
type DemandFact struct {
	SiteCode          string
	SKU               string
	SourceOrderID     string
	LineNo            int64
	DemandedUnits     int64
	State             string
	DueAt             time.Time
	AssignmentVersion string
	AsOf              time.Time
}

// ApplyDemand records one demand fact of the local demand copy (ADR 0015):
// the line's current row and the history delta, claimed and applied in ONE
// unit of work, then evaluates the SKU's pick face — the demand rate moving
// is exactly when a DEMAND_COVER face's cover moves.
type ApplyDemand struct {
	Intake
	Demand ports.DemandView
	// Eval re-runs detection for the SKU's pick face; nil means not wired
	// (a read-only copy, as in the unit tests of the view itself).
	Eval Evaluator
}

// Handle runs the use case. A payload that can never be applied is wrapped in
// ErrInvalidEvent before anything is claimed.
func (uc *ApplyDemand) Handle(ctx context.Context, eventID string, f DemandFact) (Outcome, error) {
	change, err := demandChange(eventID, f)
	if err != nil {
		return "", invalid(err)
	}
	return uc.apply(ctx, DemandConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if err := uc.Demand.ApplyChange(ctx, change); err != nil {
			return "", fmt.Errorf("apply demand change: %w", err)
		}
		if err := uc.Eval.EvaluateSKU(ctx, change.SiteCode, change.SKU); err != nil {
			return "", err
		}
		return OutcomeApplied, nil
	})
}

// demandChange validates a decoded fact and stamps it with the event identity.
func demandChange(eventID string, f DemandFact) (repository.DemandChange, error) {
	if shared.IsBlank(f.SiteCode) || shared.IsBlank(f.SKU) {
		return repository.DemandChange{}, errors.New("site_code and sku are required")
	}
	if shared.IsBlank(f.SourceOrderID) {
		return repository.DemandChange{}, errors.New("source_order_id is required")
	}
	if f.LineNo < 1 {
		return repository.DemandChange{}, fmt.Errorf("line_no must be at least 1, got %d", f.LineNo)
	}
	if f.DemandedUnits < 1 {
		return repository.DemandChange{}, fmt.Errorf("demanded_units must be at least 1, got %d", f.DemandedUnits)
	}
	if f.State != repository.DemandActive && f.State != repository.DemandRemoved {
		return repository.DemandChange{}, fmt.Errorf("state must be ACTIVE or REMOVED, got %q", f.State)
	}
	if shared.IsBlank(f.AssignmentVersion) {
		return repository.DemandChange{}, errors.New("assignment_version is required")
	}
	if f.DueAt.IsZero() {
		return repository.DemandChange{}, errors.New("due_at is required")
	}
	if f.AsOf.IsZero() {
		return repository.DemandChange{}, errors.New("the event time is required")
	}
	return repository.DemandChange{
		SiteCode: f.SiteCode, SKU: f.SKU, SourceOrderID: f.SourceOrderID, LineNo: f.LineNo,
		DemandedUnits: f.DemandedUnits, State: f.State, DueAt: f.DueAt.UTC(),
		AssignmentVersion: f.AssignmentVersion, EventID: eventID, EventTime: f.AsOf.UTC(),
	}, nil
}
