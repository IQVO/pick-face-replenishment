//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/postgres"
	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
	"github.com/claudioed/pick-face-replenishment/internal/testing/pgtest"
)

// TestTheDemandCoverPolicyRoundtrips pins the slice-3 persistence path (ADR
// 0015): a DEMAND_COVER policy saves with its kind and cover parameters (the
// MIN_MAX columns at their sentinels, NULL cover parameters never written for
// a MIN_MAX policy) and reads back as the same value.
func TestTheDemandCoverPolicyRoundtrips(t *testing.T) {
	pool := pgtest.NewPool(t)
	repo := postgres.NewPolicyRepo(pool)
	ctx := context.Background()
	at := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

	cover, err := policy.NewDemandCover("S1", "SKU-1", 5, 14)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, repository.PolicyRecord{Policy: cover, DeclaredAt: at}, 0); err != nil {
		t.Fatal(err)
	}
	back, err := repo.Get(ctx, "S1", "SKU-1")
	if err != nil {
		t.Fatal(err)
	}
	if back.Policy.Kind != policy.KindDemandCover || back.Policy.TargetDaysOfCover != 5 ||
		back.Policy.DemandWindowDays != 14 || back.Policy.Version != 1 ||
		back.Policy.MinQty != 0 || back.Policy.MaxQty != 1 || back.Policy.Multiple != 1 {
		t.Fatalf("roundtrip = %+v, want DEMAND_COVER 5/14 v1 with sentinels", back.Policy)
	}
	if !back.DeclaredAt.Equal(at) {
		t.Fatalf("declared_at = %s, want %s", back.DeclaredAt, at)
	}

	// A MIN_MAX redeclaration over it: the cover columns go NULL again and
	// the kind column flips back.
	next, err := back.Policy.WithBounds(10, 60, 6)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, repository.PolicyRecord{Policy: next, DeclaredAt: at}, 1); err != nil {
		t.Fatal(err)
	}
	roundtripped, err := repo.Get(ctx, "S1", "SKU-1")
	if err != nil {
		t.Fatal(err)
	}
	if roundtripped.Policy.Kind != "" || roundtripped.Policy.MaxQty != 60 || roundtripped.Policy.Version != 2 {
		t.Fatalf("MIN_MAX redeclaration = %+v, want MIN_MAX at v2", roundtripped.Policy)
	}

	// And back to DEMAND_COVER once more, through the use case's switch path.
	again, err := roundtripped.Policy.WithCover(2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, repository.PolicyRecord{Policy: again, DeclaredAt: at}, 2); err != nil {
		t.Fatal(err)
	}
	final, err := repo.Get(ctx, "S1", "SKU-1")
	if err != nil {
		t.Fatal(err)
	}
	if final.Policy.Kind != policy.KindDemandCover || final.Policy.TargetDaysOfCover != 2 ||
		final.Policy.DemandWindowDays != policy.DefaultDemandWindowDays || final.Policy.Version != 3 {
		t.Fatalf("kind switch back = %+v, want DEMAND_COVER 2/7 at v3", final.Policy)
	}
}
