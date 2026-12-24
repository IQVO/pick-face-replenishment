package policy_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
)

// The model-based test of the Policy value (fleet standard section 2; it replaces the
// wave-1 TestPolicyRedeclarationModelProp). The model holds the rule, the source, the stale
// flag, the parameters and the version as plain fields; every expected Policy and
// Declaration is built from it with the site and SKU written as literals, never read back
// from the value under test.

const (
	modelSite = "S1"
	modelSKU  = "SKU-1"
)

type policyRecord struct {
	cover          bool
	derived, stale bool
	min, max, mult int64
	target, window int64
	version        int64
}

type policyModelHarness struct {
	cov   *modelCoverage
	p     policy.Policy
	m     policyRecord
	clock time.Time
}

// expected is the Policy the model predicts.
func (m policyRecord) expected() policy.Policy {
	p := policy.Policy{
		SiteID: modelSite, SKU: modelSKU, MinQty: m.min, MaxQty: m.max, Multiple: m.mult,
		Version: m.version, Source: policy.SourceDeclared, Stale: m.stale,
	}
	if m.derived {
		p.Source = policy.SourcePackDerived
	}
	if m.cover {
		p.Kind, p.TargetDaysOfCover, p.DemandWindowDays = policy.KindDemandCover, m.target, m.window
	}
	return p
}

func (m policyRecord) label() string {
	switch {
	case m.cover:
		return "DEMAND_COVER"
	case m.stale:
		return "STALE"
	case m.derived:
		return "PACK_DERIVED"
	}
	return "DECLARED"
}

// drawModelBounds draws valid bounds and multiple three times in four, else breaks exactly
// one of them; it returns the error the rule order predicts and its label.
func drawModelBounds(t *rapid.T) (lo, hi, n int64, label string, want error) {
	lo = rapid.Int64Range(0, 20).Draw(t, "min")
	hi = lo + rapid.SampledFrom([]int64{1, rapid.Int64Range(1, 60).Draw(t, "spanAny")}).Draw(t, "span")
	n = rapid.SampledFrom([]int64{1, rapid.Int64Range(1, 12).Draw(t, "nAny")}).Draw(t, "n")
	switch rapid.IntRange(0, 7).Draw(t, "boundsFault") {
	case 0:
		lo = -1
		return lo, hi, n, "bounds", policy.ErrInvalidBounds
	case 1:
		hi = lo - rapid.Int64Range(0, 1).Draw(t, "under")
		return lo, hi, n, "bounds", policy.ErrInvalidBounds
	case 2:
		n = rapid.Int64Range(-1, 0).Draw(t, "nLow")
		return lo, hi, n, "multiple", policy.ErrInvalidMultiple
	}
	return lo, hi, n, "", nil
}

// expect asserts a refusal (the documented error and a zero Policy) or applies the model
// update and adopts the result; the invariant check then compares it with the model.
func (h *policyModelHarness) expect(t *rapid.T, label string, next policy.Policy, err, want error, apply func()) {
	switch {
	case want != nil && (!errors.Is(err, want) || next != (policy.Policy{})):
		t.Fatalf("%s: (%+v, %v), want (zero, %v)", label, next, err, want)
	case want == nil && err != nil:
		t.Fatalf("%s: %v", label, err)
	case want == nil:
		h.cov.ran("ok:" + label)
		apply()
		h.p = next
	default:
		h.cov.ran("err:" + label)
	}
}

func (h *policyModelHarness) withBounds(t *rapid.T) {
	lo, hi, n, why, want := drawModelBounds(t)
	next, err := h.p.WithBounds(lo, hi, n)
	label := "bounds"
	if want != nil {
		label += ":" + why
	}
	h.expect(t, label, next, err, want, func() {
		h.m = policyRecord{min: lo, max: hi, mult: n, version: h.m.version + 1}
	})
}

func (h *policyModelHarness) withPackDerived(t *rapid.T) {
	lo, hi, n, why, want := drawModelBounds(t)
	next, err := h.p.WithPackDerivedBounds(lo, hi, n)
	label := "pack"
	if want != nil {
		label += ":" + why
	}
	h.expect(t, label, next, err, want, func() {
		h.m = policyRecord{derived: true, min: lo, max: hi, mult: n, version: h.m.version + 1}
	})
}

func (h *policyModelHarness) withCover(t *rapid.T) {
	target := rapid.SampledFrom([]int64{0, 1, rapid.Int64Range(-1, 10).Draw(t, "targetAny")}).Draw(t, "target")
	window := rapid.SampledFrom([]int64{0, 1, rapid.Int64Range(-1, 14).Draw(t, "windowAny")}).Draw(t, "window")
	next, err := h.p.WithCover(target, window)
	effTarget, effWindow := target, window
	if effTarget == 0 {
		effTarget = 3 // ADR 0015 default target days of cover
	}
	if effWindow == 0 {
		effWindow = 7 // ADR 0015 default demand window
	}
	var want error
	label := "cover"
	if effTarget < 1 || effWindow < 1 {
		want, label = policy.ErrInvalidCoverParams, "cover:params"
	}
	h.expect(t, label, next, err, want, func() {
		h.m = policyRecord{cover: true, min: 0, max: 1, mult: 1, target: effTarget, window: effWindow, version: h.m.version + 1}
	})
}

func (h *policyModelHarness) rederive(t *rapid.T) {
	units := rapid.SampledFrom([]int64{h.m.mult, h.m.mult + 1, 0, -1, rapid.Int64Range(1, 12).Draw(t, "unitsAny")}).Draw(t, "units")
	next, changed, err := h.p.Rederive(units)
	if h.m.derived && h.m.mult == units && !h.m.stale {
		if err != nil || changed || next != h.m.expected() {
			t.Fatalf("Rederive(same multiple) = (%+v, %v, %v), want the policy back unchanged", next, changed, err)
		}
		h.cov.ran("noop:rederive")
		return
	}
	var want error
	label := "rederive"
	switch {
	case !h.m.derived:
		want, label = policy.ErrNotPackDerived, "rederive:notDerived"
	case units < 1:
		want, label = policy.ErrInvalidMultiple, "rederive:multiple"
	}
	if changed != (want == nil) {
		t.Fatalf("Rederive(%d): changed=%v, want %v", units, changed, want == nil)
	}
	h.expect(t, label, next, err, want, func() {
		h.m.mult, h.m.stale, h.m.version = units, false, h.m.version+1
	})
}

func (h *policyModelHarness) markStale(t *rapid.T) {
	next, changed, err := h.p.MarkStale()
	if h.m.derived && h.m.stale {
		if err != nil || changed || next != h.m.expected() {
			t.Fatalf("MarkStale on a stale policy = (%+v, %v, %v), want it back unchanged", next, changed, err)
		}
		h.cov.ran("noop:stale")
		return
	}
	var want error
	label := "stale"
	if !h.m.derived {
		want, label = policy.ErrNotPackDerived, "stale:notDerived"
	}
	if changed != (want == nil) {
		t.Fatalf("MarkStale: changed=%v, want %v", changed, want == nil)
	}
	h.expect(t, label, next, err, want, func() {
		h.m.stale, h.m.version = true, h.m.version+1
	})
}

// observe reads RoundDown against a naive oracle: count down from n to the first multiple.
func (h *policyModelHarness) observe(t *rapid.T) {
	n := rapid.SampledFrom([]int64{-1, 0, h.m.mult - 1, h.m.mult, 2 * h.m.mult, rapid.Int64Range(-5, 300).Draw(t, "nAny")}).Draw(t, "roundN")
	want := int64(0)
	for x := n; x >= h.m.mult; x-- {
		if x%h.m.mult == 0 {
			want = x
			break
		}
	}
	if got := h.p.RoundDown(n); got != want {
		t.Fatalf("RoundDown(%d) with multiple %d = %d, want %d", n, h.m.mult, got, want)
	}
}

// check is the invariant: the policy equals the model, its declaration carries the model's
// fields at the given instant in UTC, and it survives the restore path the repository uses.
func (h *policyModelHarness) check(t *rapid.T) {
	want := h.m.expected()
	if h.p != want {
		t.Fatalf("policy\n got %+v\nwant %+v", h.p, want)
	}
	h.clock = h.clock.Add(time.Hour)
	at := h.clock.In(time.FixedZone("BRT", -3*60*60))
	d := h.p.Declaration(at)
	wantDecl := policy.Declaration{
		SiteID: modelSite, SKU: modelSKU, MinQty: h.m.min, MaxQty: h.m.max, Multiple: h.m.mult,
		Source: want.Source, Kind: want.Kind, TargetDaysOfCover: h.m.target, DemandWindowDays: h.m.window,
		Version: h.m.version, DeclaredAt: h.clock,
	}
	if !reflect.DeepEqual(d, wantDecl) {
		t.Fatalf("declaration\n got %+v\nwant %+v", d, wantDecl)
	}
	var back policy.Policy
	var err error
	if h.m.cover {
		back, err = policy.RestoreDemandCover(modelSite, modelSKU, h.m.target, h.m.window, h.m.version)
	} else {
		back, err = policy.RestoreWith(modelSite, modelSKU, h.m.min, h.m.max, h.m.mult, h.m.version, want.Source, h.m.stale)
	}
	if err != nil || back != want {
		t.Fatalf("restoring the model state gave (%+v, %v), want %+v", back, err, want)
	}
	h.cov.reached(h.m.label())
}

// start builds the first policy through one of the three factories.
func startPolicy(t *rapid.T) (policy.Policy, policyRecord) {
	lo := rapid.Int64Range(0, 20).Draw(t, "min0")
	hi := lo + rapid.Int64Range(1, 60).Draw(t, "span0")
	n := rapid.Int64Range(1, 10).Draw(t, "n0")
	var p policy.Policy
	var err error
	var m policyRecord
	switch rapid.IntRange(0, 2).Draw(t, "factory") {
	case 0:
		p, err = policy.New(modelSite, modelSKU, lo, hi, n)
		m = policyRecord{min: lo, max: hi, mult: n, version: 1}
	case 1:
		p, err = policy.NewPackDerived(modelSite, modelSKU, lo, hi, n)
		m = policyRecord{derived: true, min: lo, max: hi, mult: n, version: 1}
	default:
		target, window := rapid.Int64Range(1, 9).Draw(t, "target0"), rapid.Int64Range(1, 14).Draw(t, "window0")
		p, err = policy.NewDemandCover(modelSite, modelSKU, target, window)
		m = policyRecord{cover: true, min: 0, max: 1, mult: 1, target: target, window: window, version: 1}
	}
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	return p, m
}

func runPolicyModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		p, m := startPolicy(t)
		h := &policyModelHarness{cov: cov, p: p, m: m, clock: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)}
		t.Repeat(cov.wrap(map[string]func(*rapid.T){
			"bounds": h.withBounds, "pack": h.withPackDerived, "cover": h.withCover,
			"rederive": h.rederive, "stale": h.markStale, "observe": h.observe, "": h.check,
		}))
	})
}

// TestPolicyModelProp: any sequence of redeclarations (bounds, pack-derived, cover),
// re-derivations and stale flags, each sometimes breaking exactly one rule, keeps the
// policy equal to the model: a refusal is the documented error and returns the zero
// policy, a no-op re-derivation or stale flag returns the policy unchanged with
// changed=false, every real change bumps the version by one, the declaration mirrors the
// model in UTC, RoundDown matches a naive count-down, and every reached state restores.
func TestPolicyModelProp(t *testing.T) { runPolicyModel(t, nil) }

// TestPolicyModelPropCoverage: at the default 100 checks every command runs, is accepted,
// is refused for each reason, the two no-ops happen and every state is reached.
func TestPolicyModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runPolicyModel(t, cov)
	cov.require(t, []string{
		"ok:bounds", "ok:pack", "ok:cover", "ok:rederive", "ok:stale",
		"err:bounds:bounds", "err:bounds:multiple", "err:pack:bounds", "err:pack:multiple", "err:cover:params",
		"err:rederive:notDerived", "err:rederive:multiple", "err:stale:notDerived", "noop:rederive", "noop:stale",
	}, []string{"DECLARED", "PACK_DERIVED", "STALE", "DEMAND_COVER"})
}
