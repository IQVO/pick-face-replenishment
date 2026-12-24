package detection_test

import (
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/domain/detection"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

const propForward = "FWD-1"

var propAt = time.Date(2026, 10, 17, 9, 30, 0, 0, time.UTC)

func drawReserve(t *rapid.T) []detection.ReserveBin {
	codes := []string{propForward, "RSV-1", "RSV-2", "RSV-3", "RSV-10"}
	n := rapid.IntRange(0, 6).Draw(t, "bins")
	out := make([]detection.ReserveBin, n)
	for i := range out {
		out[i] = detection.ReserveBin{
			Bin:      rapid.SampledFrom(codes).Draw(t, "bin"),
			OnHand:   rapid.Int64Range(-5, 120).Draw(t, "binOnHand"),
			Reserved: rapid.Int64Range(0, 40).Draw(t, "binReserved"),
		}
	}
	return out
}

func drawPolicy(t *rapid.T) *policy.Policy {
	var p policy.Policy
	var err error
	switch rapid.IntRange(0, 3).Draw(t, "kind") {
	case 0:
		return nil
	case 1:
		p, err = policy.NewDemandCover("S1", "SKU-1", rapid.Int64Range(0, 6).Draw(t, "target"), rapid.Int64Range(0, 14).Draw(t, "window"))
	default:
		lo := rapid.Int64Range(0, 30).Draw(t, "min")
		p, err = policy.New("S1", "SKU-1", lo, lo+rapid.Int64Range(1, 60).Draw(t, "span"), rapid.Int64Range(1, 12).Draw(t, "mult"))
	}
	if err != nil {
		t.Fatalf("policy: %v", err)
	}
	return &p
}

func drawInput(t *rapid.T) detection.Input {
	in := detection.Input{
		Face: detection.PickFace{
			Site: "S1", ForwardBin: propForward, SKU: "SKU-1",
			OnHand: rapid.Int64Range(-10, 150).Draw(t, "onHand"), Reserved: rapid.Int64Range(0, 40).Draw(t, "reserved"),
		},
		Policy:      drawPolicy(t),
		Reserve:     drawReserve(t),
		DemandUnits: rapid.Int64Range(-5, 400).Draw(t, "demand"),
	}
	if rapid.IntRange(0, 3).Draw(t, "open") == 0 {
		in.Open = &detection.OpenRequest{Quantity: rapid.Int64Range(1, 50).Draw(t, "openQty")}
	}
	return in
}

// oracleChoose restates fullest-reserve-bin-v1 independently: among bins other than the
// forward bin with at least 1 usable unit, the most usable, ties to the smallest code.
func oracleChoose(forward string, reserve []detection.ReserveBin) (detection.ReserveBin, bool) {
	var best detection.ReserveBin
	found := false
	for _, b := range reserve {
		if b.Bin == forward || b.Usable() < 1 {
			continue
		}
		if !found || b.Usable() > best.Usable() || b.Usable() == best.Usable() && (b.Bin < best.Bin || b.Bin == best.Bin && b.OnHand > best.OnHand) {
			best, found = b, true
		}
	}
	return best, found
}

// TestFullestReserveChoosesTheOracleBinProp: Choose returns the independently computed
// fullest bin, never the forward bin, whatever order the candidates arrive in.
func TestFullestReserveChoosesTheOracleBinProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		reserve := drawReserve(t)
		want, wantOK := oracleChoose(propForward, reserve)
		got, ok := detection.FullestReserve{}.Choose(propForward, reserve)
		if ok != wantOK || got != want {
			t.Fatalf("Choose(%+v) = %+v,%v; want %+v,%v", reserve, got, ok, want, wantOK)
		}
		shuffled := rapid.Permutation(reserve).Draw(t, "order")
		if got2, ok2 := (detection.FullestReserve{}).Choose(propForward, shuffled); ok2 != ok || got2 != got {
			t.Fatalf("Choose depends on candidate order: %+v vs %+v", got2, got)
		}
	})
}

// TestDetectRaiseIsAlwaysAPlannableRequestProp: for any face, policy (none, MIN_MAX or
// DEMAND_COVER), open request, reserve bins and demand, Detect is order independent,
// reports Available/Projected as defined, follows the verdict precedence and, when it
// raises, returns parameters that replenishment.Plan accepts, that never overfill the
// face, never draw more than the source holds and respect the policy multiple.
func TestDetectRaiseIsAlwaysAPlannableRequestProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := drawInput(t)
		src := detection.FullestReserve{}
		out := detection.Detect(in, src)

		reversed := slices.Clone(in.Reserve)
		slices.Reverse(reversed)
		other := in
		other.Reserve = reversed
		if again := detection.Detect(other, src); again != out {
			t.Fatalf("Detect depends on reserve order: %+v vs %+v", again, out)
		}
		checkVerdict(t, in, out)
		if out.Kind == detection.KindRaise {
			checkRaise(t, in, out)
		}
	})
}

func checkVerdict(t *rapid.T, in detection.Input, out detection.Outcome) {
	avail := in.Face.OnHand - in.Face.Reserved
	proj := avail
	if in.Open != nil {
		proj += in.Open.Quantity
	}
	if out.Available != avail || out.Projected != proj {
		t.Fatalf("available/projected = %d/%d, want %d/%d", out.Available, out.Projected, avail, proj)
	}
	if want, forced := forcedKind(in, proj); forced && out.Kind != want {
		t.Fatalf("kind %s, want %s (projected %d)", out.Kind, want, proj)
	}
	if out.Kind != detection.KindRaise && out.Params != (detection.Params{}) {
		t.Fatalf("a %s verdict carries parameters %+v", out.Kind, out.Params)
	}
}

// forcedKind is the verdict the precedence rules fix before any sizing happens.
func forcedKind(in detection.Input, projected int64) (detection.Kind, bool) {
	switch {
	case in.Policy == nil:
		return detection.KindNoPolicy, true
	case in.Open != nil:
		return detection.KindAlreadyOpen, true
	case in.Policy.Kind != policy.KindDemandCover && projected > in.Policy.MinQty:
		return detection.KindHealthy, true
	case in.Policy.Kind == policy.KindDemandCover && in.DemandUnits <= 0:
		return detection.KindHealthy, true
	}
	return "", false
}

func checkRaise(t *rapid.T, in detection.Input, out detection.Outcome) {
	p, par := in.Policy, out.Params
	if p == nil || in.Open != nil {
		t.Fatalf("raised without a policy or with an open request")
	}
	bin, ok := oracleChoose(in.Face.ForwardBin, in.Reserve)
	if !ok || par.SourceBin != bin.Bin || par.SourceUsable != bin.Usable() {
		t.Fatalf("source %+v usable %d, want the fullest bin %+v", par.SourceBin, par.SourceUsable, bin)
	}
	if par.Quantity < 1 || par.Quantity > par.SourceUsable || out.Projected+par.Quantity > par.PolicyMax {
		t.Fatalf("quantity %d breaks source usable %d or max %d (projected %d)", par.Quantity, par.SourceUsable, par.PolicyMax, out.Projected)
	}
	if p.Kind != policy.KindDemandCover {
		checkMinMaxRaise(t, *p, out)
	}
	if _, err := replenishment.Plan(replenishment.PlanInput{
		RequestID: "repl-1", SiteID: in.Face.Site, SKU: in.Face.SKU, ForwardBin: in.Face.ForwardBin,
		Quantity: par.Quantity, Priority: par.Priority, PolicyMin: par.PolicyMin, PolicyMax: par.PolicyMax, Projected: out.Projected,
		Source: replenishment.Source{Bin: par.SourceBin, SiteID: in.Face.Site, ReserveZone: true, Usable: par.SourceUsable}, At: propAt,
	}); err != nil {
		t.Fatalf("Plan refused the detector's own parameters %+v: %v", par, err)
	}
}

func checkMinMaxRaise(t *rapid.T, p policy.Policy, out detection.Outcome) {
	par := out.Params
	if par.Quantity%p.Multiple != 0 || out.Projected > p.MinQty || par.PolicyMin != p.MinQty || par.PolicyMax != p.MaxQty {
		t.Fatalf("MIN_MAX raise %+v for policy %+v projected %d", par, p, out.Projected)
	}
	want := replenishment.PriorityNormal
	if out.Available <= 0 {
		want = replenishment.PriorityUrgent
	}
	if par.Priority != want {
		t.Fatalf("priority %s, want %s for available %d", par.Priority, want, out.Available)
	}
}

// TestDetectMinMaxMatchesTheClosedFormProp: for a MIN_MAX policy and no open request,
// the verdict is exactly the closed form: Raise iff projected <= min and a source exists
// and one multiple fits, with quantity = RoundDown(min(RoundDown(max-projected), usable)).
func TestDetectMinMaxMatchesTheClosedFormProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := drawInput(t)
		in.Open = nil
		lo := rapid.Int64Range(0, 30).Draw(t, "lo")
		p, err := policy.New("S1", "SKU-1", lo, lo+rapid.Int64Range(1, 60).Draw(t, "span"), rapid.Int64Range(1, 12).Draw(t, "mult"))
		if err != nil {
			t.Fatalf("policy: %v", err)
		}
		in.Policy = &p
		out := detection.Detect(in, detection.FullestReserve{})
		proj := in.Face.OnHand - in.Face.Reserved
		if proj > p.MinQty {
			if out.Kind != detection.KindHealthy {
				t.Fatalf("kind %s above min", out.Kind)
			}
			return
		}
		bin, ok := oracleChoose(propForward, in.Reserve)
		qty := p.RoundDown(min(p.RoundDown(p.MaxQty-proj), bin.Usable()))
		if !ok || qty < 1 {
			if out.Kind != detection.KindNoSource {
				t.Fatalf("kind %s, want NoSource (source=%v qty=%d)", out.Kind, ok, qty)
			}
			return
		}
		if out.Kind != detection.KindRaise || out.Params.Quantity != qty || out.Params.SourceBin != bin.Bin {
			t.Fatalf("outcome %+v, want Raise of %d from %s", out, qty, bin.Bin)
		}
	})
}
