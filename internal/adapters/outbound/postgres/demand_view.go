package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
)

// DemandView is the pgxpool-backed ports.DemandView: the local copy of
// order-management's site/SKU demand (ADR 0015) in site_sku_demand_lines and
// site_sku_demand_history.
type DemandView struct {
	pool *pgxpool.Pool
}

// NewDemandView constructs a DemandView over pool.
func NewDemandView(pool *pgxpool.Pool) *DemandView { return &DemandView{pool: pool} }

// ApplyChange records one demand fact in one step: the line's current row and
// the signed history delta. A history row for the event id that exists
// already leaves everything unchanged (the processed-event claim normally
// skips a duplicate before this is reached; the history key is the guard).
func (v *DemandView) ApplyChange(ctx context.Context, c repository.DemandChange) error {
	q := queryFor(ctx, v.pool)
	if _, err := q.Exec(ctx, `
		INSERT INTO site_sku_demand_history (site_code, sku, event_id, ts, delta_units)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (site_code, sku, event_id) DO NOTHING
	`, c.SiteCode, c.SKU, c.EventID, c.EventTime.UTC(), c.Delta()); err != nil {
		return fmt.Errorf("insert demand history: %w", err)
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO site_sku_demand_lines
		    (site_code, sku, source_order_id, line_no, demanded_units, state, due_at,
		     assignment_version, last_event_id, last_event_time, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now())
		ON CONFLICT (site_code, sku, source_order_id, line_no) DO UPDATE SET
		    demanded_units = EXCLUDED.demanded_units,
		    state = EXCLUDED.state,
		    due_at = EXCLUDED.due_at,
		    assignment_version = EXCLUDED.assignment_version,
		    last_event_id = EXCLUDED.last_event_id,
		    last_event_time = EXCLUDED.last_event_time,
		    updated_at = now()
	`, c.SiteCode, c.SKU, c.SourceOrderID, c.LineNo, c.DemandedUnits, c.State, c.DueAt.UTC(),
		c.AssignmentVersion, c.EventID, c.EventTime.UTC()); err != nil {
		return fmt.Errorf("upsert demand line: %w", err)
	}
	return nil
}

// NetUnits sums the signed deltas of the trailing windowDays ending at `at`
// (half-open (start, at]), clamped at 0: a net-negative window (more demand
// removed than added) means no demand, not negative demand.
func (v *DemandView) NetUnits(ctx context.Context, siteCode, sku string, windowDays int64, at time.Time) (int64, error) {
	if windowDays < 1 {
		return 0, fmt.Errorf("demand window must be at least one day, got %d", windowDays)
	}
	end := at.UTC()
	start := end.Add(-time.Duration(windowDays) * 24 * time.Hour)
	var net int64
	err := queryFor(ctx, v.pool).QueryRow(ctx, `
		SELECT COALESCE(SUM(delta_units), 0)
		FROM site_sku_demand_history
		WHERE site_code = $1 AND sku = $2 AND ts > $3 AND ts <= $4
	`, siteCode, sku, start, end).Scan(&net)
	if err != nil {
		return 0, fmt.Errorf("sum demand window: %w", err)
	}
	if net < 0 {
		return 0, nil
	}
	return net, nil
}
