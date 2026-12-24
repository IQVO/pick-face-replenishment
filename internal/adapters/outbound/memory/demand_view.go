package memory

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
)

// demandLineKey is the natural key of one demand line row.
type demandLineKey struct {
	site, sku, order string
	line             int64
}

// DemandView is the in-memory ports.DemandView: the per-line current demand
// copy plus the timestamped history the rolling rate is derived from (ADR
// 0015). Unit and BDD tests only; the runtime is Postgres.
type DemandView struct {
	mu      sync.Mutex
	lines   map[demandLineKey]repository.DemandChange
	history map[string]repository.DemandChange // keyed by event id
}

// NewDemandView constructs an empty DemandView.
func NewDemandView() *DemandView {
	return &DemandView{
		lines:   map[demandLineKey]repository.DemandChange{},
		history: map[string]repository.DemandChange{},
	}
}

// ApplyChange implements ports.DemandView. A fact whose event id is already
// applied changes nothing.
func (v *DemandView) ApplyChange(_ context.Context, c repository.DemandChange) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, seen := v.history[c.EventID]; seen {
		return nil
	}
	v.history[c.EventID] = c
	v.lines[demandLineKey{c.SiteCode, c.SKU, c.SourceOrderID, c.LineNo}] = c
	return nil
}

// NetUnits implements ports.DemandView: the net units of the trailing
// windowDays ending at `at` (half-open (start, at]), clamped at 0.
func (v *DemandView) NetUnits(_ context.Context, siteCode, sku string, windowDays int64, at time.Time) (int64, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	end := at.UTC()
	start := end.Add(-time.Duration(windowDays) * 24 * time.Hour)
	var net int64
	for _, c := range v.history {
		ts := c.EventTime.UTC()
		if c.SiteCode == siteCode && c.SKU == sku && ts.After(start) && !ts.After(end) {
			net += c.Delta()
		}
	}
	if net < 0 {
		return 0, nil
	}
	return net, nil
}

// Snapshot implements Snapshotter.
func (v *DemandView) Snapshot() func() {
	v.mu.Lock()
	defer v.mu.Unlock()
	savedLines, savedHistory := maps.Clone(v.lines), maps.Clone(v.history)
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.lines, v.history = savedLines, savedHistory
	}
}
