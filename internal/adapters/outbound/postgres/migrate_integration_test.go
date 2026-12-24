//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/postgres"
	"github.com/claudioed/pick-face-replenishment/internal/testing/pgtest"
)

func migrator(t *testing.T, url string) interface {
	Migrate(version uint) error
	Steps(n int) error
	Down() error
	Version() (uint, bool, error)
	Close() (error, error)
} {
	t.Helper()
	m, err := postgres.Migrator(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.Close() })
	return m
}

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMigrationsApplyAndRunAgainAsANoOp(t *testing.T) {
	url := pgtest.EmptyURL(t)
	if got := pgtest.Schema(t, url); got != "" {
		t.Fatalf("the database must start empty, got:\n%s", got)
	}
	mustNil(t, postgres.RunMigrations(url))
	full := pgtest.Schema(t, url)
	for _, table := range []string{
		"policies", "replenishment_requests", "bin_stock_levels", "forward_assignments", "forward_assignment_maps",
		"zones", "locations", "processed_events", "outbox_events", "idempotency_keys", "pack_levels",
		"site_sku_demand_lines", "site_sku_demand_history",
	} {
		if !strings.Contains(full, "col "+table+".") {
			t.Fatalf("table %s missing from the migrated schema", table)
		}
	}
	mustNil(t, postgres.RunMigrations(url))
	if again := pgtest.Schema(t, url); again != full {
		t.Fatalf("a second run changed the schema:\n%s", again)
	}
}

// TestEveryDownRecreatesThePreviousSchemaExactly walks the migrations one step
// at a time in both directions and compares the schema at each version with the
// one first seen when going up.
func TestEveryDownRecreatesThePreviousSchemaExactly(t *testing.T) {
	url := pgtest.EmptyURL(t)
	m := migrator(t, url)
	seen := map[uint]string{0: pgtest.Schema(t, url)}
	var top uint
	for {
		if err := m.Steps(1); err != nil {
			break // no next migration
		}
		v, dirty, err := m.Version()
		mustNil(t, err)
		if dirty {
			t.Fatalf("version %d is dirty", v)
		}
		seen[v], top = pgtest.Schema(t, url), v
	}
	if top < 2 {
		t.Fatalf("expected at least two migrations, top version is %d", top)
	}
	for v := top; v > 0; v-- {
		mustNil(t, m.Steps(-1))
		if got := pgtest.Schema(t, url); got != seen[v-1] {
			t.Fatalf("down from %d did not recreate version %d:\n got:\n%s\nwant:\n%s", v, v-1, got, seen[v-1])
		}
	}
	if seen[0] != "" {
		t.Fatalf("version 0 must be an empty schema, got:\n%s", seen[0])
	}
	mustNil(t, m.Migrate(top))
	if got := pgtest.Schema(t, url); got != seen[top] {
		t.Fatalf("up again does not reproduce version %d", top)
	}
}

func TestTheStaleMapMigrationIsAdditive(t *testing.T) {
	url := pgtest.EmptyURL(t)
	m := migrator(t, url)
	mustNil(t, m.Migrate(1))
	before := pgtest.Schema(t, url)
	if strings.Contains(before, "forward_assignment_maps") {
		t.Fatal("version 1 must not have the stamp table")
	}
	mustNil(t, m.Migrate(2))
	after := pgtest.Schema(t, url)
	for _, line := range strings.Split(strings.TrimSpace(before), "\n") {
		if !strings.Contains(after, line+"\n") {
			t.Fatalf("migration 2 changed or removed %q", line)
		}
	}
	if !strings.Contains(after, "col forward_assignment_maps.plan_id") || !strings.Contains(after, "col forward_assignment_maps.approved_at") {
		t.Fatalf("migration 2 lacks the stamp columns:\n%s", after)
	}
}

func TestMigrationsRunFromTheUnpooledURLOnly(t *testing.T) {
	// A bad DATABASE_URL (the pooled one) is irrelevant when the direct URL is
	// set: the binary migrates over MIGRATIONS_DATABASE_URL.
	direct := pgtest.EmptyURL(t)
	env := map[string]string{"MIGRATIONS_DATABASE_URL": direct, "DATABASE_URL": "postgres://nobody@127.0.0.1:1/none"}
	mustNil(t, postgres.RunMigrations(postgres.MigrationsURL(func(k string) string { return env[k] })))
	pool, err := postgres.NewPool(context.Background(), direct)
	mustNil(t, err)
	defer pool.Close()
	if n := pgtest.Count(t, pool, "forward_assignment_maps"); n != 0 {
		t.Fatalf("rows = %d", n)
	}
}

func TestThePackDerivedMigrationIsAdditiveAndKeepsExistingPoliciesDeclared(t *testing.T) {
	url := pgtest.EmptyURL(t)
	m := migrator(t, url)
	mustNil(t, m.Migrate(2))
	before := pgtest.Schema(t, url)
	pool, err := postgres.NewPool(context.Background(), url)
	mustNil(t, err)
	defer pool.Close()
	_, err = pool.Exec(context.Background(), `INSERT INTO policies (site_id, sku, min_qty, max_qty, multiple, version, declared_at)
		VALUES ('S1', 'SKU-1', 10, 60, 6, 1, now())`)
	mustNil(t, err)

	mustNil(t, m.Migrate(3))

	after := pgtest.Schema(t, url)
	for _, line := range strings.Split(strings.TrimSpace(before), "\n") {
		if !strings.Contains(after, line+"\n") {
			t.Fatalf("migration 3 changed or removed %q", line)
		}
	}
	var source string
	var stale bool
	mustNil(t, pool.QueryRow(context.Background(), `SELECT multiple_source, stale FROM policies WHERE site_id = 'S1'`).Scan(&source, &stale))
	if source != "DECLARED" || stale {
		t.Fatalf("an existing policy must stay DECLARED and not stale, got %s %v", source, stale)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE policies SET stale = true WHERE site_id = 'S1'`); err == nil {
		t.Fatal("a DECLARED policy must not be allowed to be stale")
	}
}

func TestTheDemandCoverMigrationIsAdditiveAndKeepsExistingPoliciesMinMax(t *testing.T) {
	url := pgtest.EmptyURL(t)
	m := migrator(t, url)
	mustNil(t, m.Migrate(3))
	before := pgtest.Schema(t, url)
	pool, err := postgres.NewPool(context.Background(), url)
	mustNil(t, err)
	defer pool.Close()
	_, err = pool.Exec(context.Background(), `INSERT INTO policies (site_id, sku, min_qty, max_qty, multiple, version, declared_at)
		VALUES ('S1', 'SKU-1', 10, 60, 6, 1, now())`)
	mustNil(t, err)

	mustNil(t, m.Migrate(4))

	after := pgtest.Schema(t, url)
	for _, line := range strings.Split(strings.TrimSpace(before), "\n") {
		if !strings.Contains(after, line+"\n") {
			t.Fatalf("migration 4 changed or removed %q", line)
		}
	}
	for _, table := range []string{"site_sku_demand_lines", "site_sku_demand_history"} {
		if !strings.Contains(after, "col "+table+".") {
			t.Fatalf("migration 4 lacks the %s table:\n%s", table, after)
		}
	}
	var kind string
	var target, window any
	mustNil(t, pool.QueryRow(context.Background(), `SELECT kind, target_days_of_cover, demand_window_days FROM policies WHERE site_id = 'S1'`).Scan(&kind, &target, &window))
	if kind != "MIN_MAX" || target != nil || window != nil {
		t.Fatalf("an existing policy must stay MIN_MAX with no cover parameters, got %s %v %v", kind, target, window)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE policies SET kind = 'MIN_MAX', target_days_of_cover = 3 WHERE site_id = 'S1'`); err == nil {
		t.Fatal("a MIN_MAX row must not be allowed to carry cover parameters")
	}
	if _, err := pool.Exec(context.Background(), `UPDATE policies SET kind = 'DEMAND_COVER', target_days_of_cover = 0 WHERE site_id = 'S1'`); err == nil {
		t.Fatal("a DEMAND_COVER row must not be allowed a zero cover parameter")
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO site_sku_demand_lines
		(site_code, sku, source_order_id, line_no, demanded_units, state, due_at, assignment_version, last_event_id, last_event_time)
		VALUES ('S1', 'SKU-1', 'ord-x', 0, 4, 'ACTIVE', now(), 'static-site-v1', 'e-1', now())`); err == nil {
		t.Fatal("a demand line row must not be allowed a zero line number")
	}
}
