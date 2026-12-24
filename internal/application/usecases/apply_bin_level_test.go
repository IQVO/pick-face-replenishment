package usecases_test

import (
	"testing"

	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

// A level of seller-owned stock is ignored (ADR 0016): it writes no level, so
// it neither hides the fleet level nor blocks a later fleet version, and it
// raises nothing.
func TestApplyBinLevelIgnoresASellersLevel(t *testing.T) {
	e := newEnv()
	e.seed(t)
	uc := &usecases.ApplyBinLevel{Intake: e.intake, Eval: e.eval}

	out, err := uc.Handle(bg, "evt-seller", usecases.BinLevelChange{
		SiteCode: "S1", Bin: "F-01", SKU: "SKU-1", OwnerRef: "seller-a", OnHand: 0, Version: 9,
	})
	if err != nil || out != usecases.OutcomeIgnored {
		t.Fatalf("seller level = %v, %v; want ignored", out, err)
	}
	if l, err := e.read.BinLevel(bg, "S1", "F-01", "SKU-1"); err != nil || l.OnHand != 8 || l.Version != 1 {
		t.Fatalf("seller level was written: %+v, %v", l, err)
	}
	if got := e.log.Names(); len(got) != 0 {
		t.Fatalf("a seller level must raise nothing, got %v", got)
	}

	out, err = uc.Handle(bg, "evt-fleet", usecases.BinLevelChange{
		SiteCode: "S1", Bin: "F-01", SKU: "SKU-1", OnHand: 2, Version: 2,
	})
	if err != nil || out != usecases.OutcomeApplied {
		t.Fatalf("fleet level after a seller's = %v, %v; want applied", out, err)
	}
}
