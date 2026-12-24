package detection_test

import (
	"testing"

	"github.com/claudioed/pick-face-replenishment/internal/domain/detection"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

// coverPol builds a DEMAND_COVER policy of the given parameters.
func coverPol(t *testing.T, target, window int64) *policy.Policy {
	t.Helper()
	p, err := policy.NewDemandCover("WH1", "SKU-1", target, window)
	if err != nil {
		t.Fatalf("policy.NewDemandCover: %v", err)
	}
	return &p
}

// coverIn builds a DEMAND_COVER detection: face onHand, demand units in the
// window, and one reserve bin holding 100 usable.
func coverIn(t *testing.T, p *policy.Policy, onHand, units int64) detection.Input {
	return detection.Input{
		Face:        face(onHand, 0),
		Policy:      p,
		Reserve:     bins("RSV-A", 100, 0),
		DemandUnits: units,
	}
}

// The reference arithmetic of every test below: target 3 days, window 7 days,
// 10 units of net demand (rate 10/7 units/day), so the target-cover units are
// ceil(30/7) = 5 and one day of cover is 10/7 units.
func coverP(t *testing.T) *policy.Policy { return coverPol(t, 3, 7) }

func TestCoverRaisesWithTheShortfallCeiling(t *testing.T) {
	// projected 2: shortfall = 30 - 14 = 16 units, quantity = ceil(16/7) = 3;
	// target cover 5 = projected 2 + quantity 3 exactly.
	in := coverIn(t, coverP(t), 2, 10)
	got := detection.Detect(in, v1)
	want := detection.Outcome{
		Kind: detection.KindRaise, Available: 2, Projected: 2,
		Params: detection.Params{
			SourceBin: "RSV-A", SourceUsable: 100, Quantity: 3,
			Priority: replenishment.PriorityUrgent, PolicyMin: 0, PolicyMax: 5,
		},
	}
	if got != want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestCoverQuantityIsAtLeastOneAndUrgentAtHalfTarget(t *testing.T) {
	// projected 4: shortfall = 2 units, quantity = 1 (the floor); the face
	// covers more than half the target, so NORMAL.
	got := detection.Detect(coverIn(t, coverP(t), 4, 10), v1)
	if got.Kind != detection.KindRaise || got.Params.Quantity != 1 {
		t.Fatalf("got %+v, want a Raise of 1", got)
	}
	if got.Params.PolicyMax != 5 || got.Projected+got.Params.Quantity != 5 {
		t.Fatalf("projected %d + quantity %d must equal the policy max 5", got.Projected, got.Params.Quantity)
	}
	if got.Params.Priority != replenishment.PriorityNormal {
		t.Fatalf("priority = %s, want NORMAL (more than half the target covered)", got.Params.Priority)
	}
}

func TestCoverWithoutDemandIsHealthy(t *testing.T) {
	// rate 0: no demand, no request, even at zero stock — and even when the
	// face is oversold (a negative projected level must not turn "no demand"
	// into a request).
	got := detection.Detect(coverIn(t, coverP(t), 0, 0), v1)
	if got.Kind != detection.KindHealthy {
		t.Fatalf("kind = %s, want Healthy (no demand => no request)", got.Kind)
	}
	oversold := detection.Input{
		Face:        detection.PickFace{Site: "WH1", ForwardBin: "FWD-1", SKU: "SKU-1", OnHand: 0, Reserved: 5},
		Policy:      coverP(t),
		Reserve:     bins("RSV-A", 100, 0),
		DemandUnits: 0,
	}
	if got := detection.Detect(oversold, v1); got.Kind != detection.KindHealthy {
		t.Fatalf("kind = %s, want Healthy (no demand, even oversold)", got.Kind)
	}
}

func TestCoverExactlyAtTheTargetIsHealthy(t *testing.T) {
	// projected * window == target * units exactly: cover at the target, no
	// shortfall of even one unit.
	in := coverIn(t, coverPol(t, 3, 7), 3, 7) // 3*7 == 3*7
	if got := detection.Detect(in, v1); got.Kind != detection.KindHealthy {
		t.Fatalf("kind = %s, want Healthy (cover exactly at the target)", got.Kind)
	}
}

func TestCoverHalfTheTargetIsUrgent(t *testing.T) {
	// 2 * projected * window == target * units exactly: the face covers half
	// the target days, the URGENT boundary.
	in := coverIn(t, coverPol(t, 4, 2), 7, 7) // 2*7*2 == 4*7
	got := detection.Detect(in, v1)
	if got.Kind != detection.KindRaise {
		t.Fatalf("kind = %s, want Raise", got.Kind)
	}
	if got.Params.Priority != replenishment.PriorityUrgent {
		t.Fatalf("priority = %s, want URGENT at exactly half the target cover", got.Params.Priority)
	}
}

func TestCoverAtOrAboveTheTargetIsHealthy(t *testing.T) {
	// projected 5: 5 * 7 = 35 >= 30, cover above target.
	if got := detection.Detect(coverIn(t, coverP(t), 5, 10), v1); got.Kind != detection.KindHealthy {
		t.Fatalf("kind = %s, want Healthy (cover above target)", got.Kind)
	}
}

func TestCoverTopsUpFromZeroAtUrgent(t *testing.T) {
	// projected 0: shortfall = 30, quantity = ceil(30/7) = 5, URGENT.
	got := detection.Detect(coverIn(t, coverP(t), 0, 10), v1)
	if got.Kind != detection.KindRaise || got.Params.Quantity != 5 {
		t.Fatalf("got %+v, want a Raise of 5", got)
	}
	if got.Params.Priority != replenishment.PriorityUrgent {
		t.Fatalf("priority = %s, want URGENT (nothing usable)", got.Params.Priority)
	}
}

func TestCoverPartialFillIsCappedAtTheSourceUsable(t *testing.T) {
	// shortfall 16 => 3, the source can give 2: a partial fill of 2.
	in := coverIn(t, coverP(t), 2, 10)
	in.Reserve = bins("RSV-A", 2, 0)
	got := detection.Detect(in, v1)
	if got.Kind != detection.KindRaise || got.Params.Quantity != 2 || got.Params.SourceUsable != 2 {
		t.Fatalf("got %+v, want a partial Raise of 2", got)
	}
	if got.Projected+got.Params.Quantity > got.Params.PolicyMax {
		t.Fatalf("a partial fill must not exceed the target cover: %d + %d > %d",
			got.Projected, got.Params.Quantity, got.Params.PolicyMax)
	}
}

func TestCoverWithoutAUsableSourceIsNoSource(t *testing.T) {
	in := coverIn(t, coverP(t), 2, 10)
	in.Reserve = bins("RSV-A", 0, 0)
	if got := detection.Detect(in, v1); got.Kind != detection.KindNoSource {
		t.Fatalf("kind = %s, want NoSource", got.Kind)
	}
	in.Reserve = nil
	if got := detection.Detect(in, v1); got.Kind != detection.KindNoSource {
		t.Fatalf("kind = %s, want NoSource with no candidates", got.Kind)
	}
}

func TestCoverRespectsTheOpenRequestAndNoPolicyRules(t *testing.T) {
	in := coverIn(t, coverP(t), 2, 10)
	in.Open = &detection.OpenRequest{Quantity: 4}
	if got := detection.Detect(in, v1); got.Kind != detection.KindAlreadyOpen {
		t.Fatalf("kind = %s, want AlreadyOpen", got.Kind)
	}
	in.Open = nil
	in.Policy = nil
	if got := detection.Detect(in, v1); got.Kind != detection.KindNoPolicy {
		t.Fatalf("kind = %s, want NoPolicy", got.Kind)
	}
}

func TestCoverUsesThePolicysOwnWindowAndTarget(t *testing.T) {
	// target 2, window 3, 7 units: shortfall = 14 - 1*3 = 11, quantity = ceil(11/3) = 4,
	// target cover = ceil(14/3) = 5, and 1 + 4 = 5.
	in := coverIn(t, coverPol(t, 2, 3), 1, 7)
	got := detection.Detect(in, v1)
	if got.Kind != detection.KindRaise || got.Params.Quantity != 4 || got.Params.PolicyMax != 5 {
		t.Fatalf("got %+v, want a Raise of 4 at max 5", got)
	}
	// A window the policy widens: the same demand over a 14-day window halves
	// the rate, so the same face is 1 unit short (shortfall 2, quantity 1)
	// against a target cover of ceil(30/14) = 3, and 2 + 1 = 3.
	wide := coverIn(t, coverPol(t, 3, 14), 2, 10)
	if got := detection.Detect(wide, v1); got.Kind != detection.KindRaise {
		t.Fatalf("kind = %s, want Raise", got.Kind)
	} else if got.Params.Quantity != 1 || got.Params.PolicyMax != 3 {
		t.Fatalf("got %+v, want a Raise of 1 at max 3 over a 14-day window", got)
	}
}
