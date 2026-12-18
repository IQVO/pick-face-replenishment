package policy_test

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
)

// policyModel is the oracle for a Policy: the fields the documented rules say a policy
// has after each redeclaration, derived without calling the aggregate.
type policyModel struct {
	cover          bool
	derived, stale bool
	min, max, mult int64
	target, window int64
	version        int64
}

type policyHarness struct {
	p policy.Policy
	m policyModel
}

func boundsOK(lo, hi int64) bool { return lo >= 0 && lo < hi }

func drawBounds(t *rapid.T) (lo, hi, n int64) {
	return rapid.Int64Range(-2, 30).Draw(t, "min"), rapid.Int64Range(-2, 60).Draw(t, "max"), rapid.Int64Range(-1, 12).Draw(t, "n")
}

// refused asserts an error left the policy exactly as it was (the type is a value, so
// the receiver cannot change, but a half-built result must not leak either).
func (h *policyHarness) refused(t *rapid.T, what string, got policy.Policy, err, want error) {
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
	if got != (policy.Policy{}) {
		t.Fatalf("%s: refused call returned a non-zero policy %+v", what, got)
	}
}

func (h *policyHarness) withBounds(t *rapid.T) {
	lo, hi, mult := drawBounds(t)
	next, err := h.p.WithBounds(lo, hi, mult)
	if !boundsOK(lo, hi) || mult < 1 {
		want := policy.ErrInvalidBounds
		if boundsOK(lo, hi) {
			want = policy.ErrInvalidMultiple
		}
		h.refused(t, "WithBounds", next, err, want)
		return
	}
	if err != nil {
		t.Fatalf("WithBounds(%d,%d,%d): %v", lo, hi, mult, err)
	}
	h.p = next
	h.m = policyModel{min: lo, max: hi, mult: mult, version: h.m.version + 1}
}

func (h *policyHarness) withPackDerived(t *rapid.T) {
	lo, hi, units := drawBounds(t)
	next, err := h.p.WithPackDerivedBounds(lo, hi, units)
	if !boundsOK(lo, hi) || units < 1 {
		want := policy.ErrInvalidBounds
		if boundsOK(lo, hi) {
			want = policy.ErrInvalidMultiple
		}
		h.refused(t, "WithPackDerivedBounds", next, err, want)
		return
	}
	if err != nil {
		t.Fatalf("WithPackDerivedBounds(%d,%d,%d): %v", lo, hi, units, err)
	}
	h.p = next
	h.m = policyModel{derived: true, min: lo, max: hi, mult: units, version: h.m.version + 1}
}

func (h *policyHarness) withCover(t *rapid.T) {
	target := rapid.Int64Range(-1, 10).Draw(t, "target")
	window := rapid.Int64Range(-1, 14).Draw(t, "window")
	next, err := h.p.WithCover(target, window)
	if target == 0 {
		target = policy.DefaultTargetDaysOfCover
	}
	if window == 0 {
		window = policy.DefaultDemandWindowDays
	}
	if target < 1 || window < 1 {
		h.refused(t, "WithCover", next, err, policy.ErrInvalidCoverParams)
		return
	}
	if err != nil {
		t.Fatalf("WithCover(%d,%d): %v", target, window, err)
	}
	h.p = next
	h.m = policyModel{cover: true, min: 0, max: 1, mult: 1, target: target, window: window, version: h.m.version + 1}
}

func (h *policyHarness) rederive(t *rapid.T) {
	units := rapid.Int64Range(-1, 12).Draw(t, "units")
	next, changed, err := h.p.Rederive(units)
	if !h.m.derived {
		h.refused(t, "Rederive on a non pack-derived policy", next, err, policy.ErrNotPackDerived)
		return
	}
	if h.m.mult == units && !h.m.stale {
		if err != nil || changed || next != h.p {
			t.Fatalf("Rederive(same multiple): %+v changed=%v err=%v, want the receiver back unchanged", next, changed, err)
		}
		return
	}
	if units < 1 {
		h.refused(t, "Rederive(units<1)", next, err, policy.ErrInvalidMultiple)
		return
	}
	if err != nil || !changed {
		t.Fatalf("Rederive(%d): changed=%v err=%v", units, changed, err)
	}
	h.p = next
	h.m.mult, h.m.stale, h.m.version = units, false, h.m.version+1
}

func (h *policyHarness) markStale(t *rapid.T) {
	next, changed, err := h.p.MarkStale()
	if !h.m.derived {
		h.refused(t, "MarkStale on a non pack-derived policy", next, err, policy.ErrNotPackDerived)
		return
	}
	if h.m.stale {
		if err != nil || changed || next != h.p {
			t.Fatalf("MarkStale on a stale policy: %+v changed=%v err=%v, want unchanged", next, changed, err)
		}
		return
	}
	if err != nil || !changed {
		t.Fatalf("MarkStale: changed=%v err=%v", changed, err)
	}
	h.p = next
	h.m.stale, h.m.version = true, h.m.version+1
}

// check holds after every step: the policy equals the model field by field, its
// declaration mirrors it, it survives Restore, and RoundDown is the floor to a multiple.
func (h *policyHarness) check(t *rapid.T) {
	h.checkFields(t)
	h.checkDeclaration(t)
	h.checkRestore(t)
	h.checkRoundDown(t)
}

func (h *policyHarness) checkFields(t *rapid.T) {
	p, m := h.p, h.m
	if p.Version != m.version || p.MinQty != m.min || p.MaxQty != m.max || p.Multiple != m.mult || p.Stale != m.stale {
		t.Fatalf("policy %+v does not match model %+v", p, m)
	}
	if (p.Kind == policy.KindDemandCover) != m.cover || p.TargetDaysOfCover != m.target || p.DemandWindowDays != m.window {
		t.Fatalf("policy kind/cover %+v does not match model %+v", p, m)
	}
	if (p.Source == policy.SourcePackDerived) != m.derived || (p.Source != policy.SourcePackDerived && p.Source != policy.SourceDeclared) {
		t.Fatalf("policy source %q, model derived=%v", p.Source, m.derived)
	}
}

func (h *policyHarness) checkDeclaration(t *rapid.T) {
	p := h.p
	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	d := p.Declaration(at)
	if d.Version != p.Version || d.MinQty != p.MinQty || d.MaxQty != p.MaxQty || d.Multiple != p.Multiple || d.Source != p.Source || d.Kind != p.Kind || !d.DeclaredAt.Equal(at) {
		t.Fatalf("declaration %+v does not mirror policy %+v", d, p)
	}
}

func (h *policyHarness) checkRestore(t *rapid.T) {
	p := h.p
	var back policy.Policy
	var err error
	if p.Kind == policy.KindDemandCover {
		back, err = policy.RestoreDemandCover(p.SiteID, p.SKU, p.TargetDaysOfCover, p.DemandWindowDays, p.Version)
	} else {
		back, err = policy.RestoreWith(p.SiteID, p.SKU, p.MinQty, p.MaxQty, p.Multiple, p.Version, p.Source, p.Stale)
	}
	if err != nil || back != p {
		t.Fatalf("restoring %+v gave %+v, %v", p, back, err)
	}
}

func (h *policyHarness) checkRoundDown(t *rapid.T) {
	n := rapid.Int64Range(-5, 500).Draw(t, "n")
	r := h.p.RoundDown(n)
	mult := h.p.Multiple
	if r < 0 || r > max(n, 0) || r%mult != 0 {
		t.Fatalf("RoundDown(%d) = %d with multiple %d is not a multiple in [0, n]", n, r, mult)
	}
	if n >= mult && n-r >= mult {
		t.Fatalf("RoundDown(%d) = %d with multiple %d is not the largest such multiple", n, r, mult)
	}
	if n < mult && r != 0 {
		t.Fatalf("RoundDown(%d) = %d below one multiple (%d), want 0", n, r, mult)
	}
}

// TestPolicyRedeclarationModelProp: random redeclarations, re-derivations and stale
// flags over a policy keep it equal to the model (version +1 per real change, none for a
// no-op or a refusal; a declared policy never re-derives; only a pack-derived policy
// is ever stale; a cover policy carries the sentinel bounds) and always restorable.
func TestPolicyRedeclarationModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		lo, hi := rapid.Int64Range(0, 20).Draw(t, "min0"), rapid.Int64Range(21, 80).Draw(t, "max0")
		mult := rapid.Int64Range(1, 10).Draw(t, "mult0")
		p, err := policy.New("S1", "SKU-1", lo, hi, mult)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		h := &policyHarness{p: p, m: policyModel{min: lo, max: hi, mult: mult, version: 1}}
		t.Repeat(map[string]func(*rapid.T){
			"bounds": h.withBounds, "pack": h.withPackDerived, "cover": h.withCover,
			"rederive": h.rederive, "stale": h.markStale, "": h.check,
		})
	})
}
