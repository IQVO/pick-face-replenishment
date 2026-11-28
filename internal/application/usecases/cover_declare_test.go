package usecases_test

import (
	"errors"
	"testing"

	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
)

// coverInput is a DEMAND_COVER declaration for the tests.
func coverInput(site string, target, window int64) usecases.DeclarePolicyInput {
	return usecases.DeclarePolicyInput{
		SiteID: site, SKU: "SKU-1", Kind: policy.KindDemandCover,
		TargetDaysOfCover: target, DemandWindowDays: window,
	}
}

func TestDeclareDemandCoverDefaults(t *testing.T) {
	e := newPackEnv()

	rec, err := e.declare.Handle(bg, coverInput("S1", 0, 0))
	if err != nil {
		t.Fatalf("declare with defaults: %v", err)
	}
	p := rec.Policy
	if p.Kind != policy.KindDemandCover || p.TargetDaysOfCover != policy.DefaultTargetDaysOfCover ||
		p.DemandWindowDays != policy.DefaultDemandWindowDays || p.Version != 1 {
		t.Fatalf("got %+v, want DEMAND_COVER 3/7 v1", p)
	}
	if p.MinQty != 0 || p.MaxQty != 1 || p.Multiple != 1 || p.Source != policy.SourceDeclared {
		t.Fatalf("the MIN_MAX sentinels must hold: %+v", p)
	}

	decls := e.log.Declarations()
	if len(decls) != 1 || decls[0].Kind != policy.KindDemandCover || decls[0].TargetDaysOfCover != policy.DefaultTargetDaysOfCover {
		t.Fatalf("the fact must carry the cover parameters: %+v", decls)
	}
}

func TestDeclareDemandCoverExplicitParameters(t *testing.T) {
	e := newPackEnv()

	rec, err := e.declare.Handle(bg, coverInput("S1", 5, 14))
	if err != nil {
		t.Fatalf("declare explicit: %v", err)
	}
	if rec.Policy.TargetDaysOfCover != 5 || rec.Policy.DemandWindowDays != 14 {
		t.Fatalf("got %+v, want 5/14", rec.Policy)
	}
}

func TestDeclareDemandCoverRedeclarationReplacesTheRuleWholesale(t *testing.T) {
	e := newPackEnv()
	if _, err := e.declare.Handle(bg, usecases.DeclarePolicyInput{SiteID: "S1", SKU: "SKU-1", MinQty: 10, MaxQty: 60, Multiple: 6}); err != nil {
		t.Fatalf("declare MIN_MAX: %v", err)
	}

	ifMatch := int64(1)
	switched, err := e.declare.Handle(bg, coverInputWithIfMatch("S1", 0, 0, &ifMatch))
	if err != nil {
		t.Fatalf("switch MIN_MAX to DEMAND_COVER: %v", err)
	}
	if switched.Policy.Kind != policy.KindDemandCover || switched.Policy.Version != 2 ||
		switched.Policy.MaxQty != 1 || switched.Policy.Multiple != 1 {
		t.Fatalf("got %+v, want DEMAND_COVER at v2 with reset sentinels", switched.Policy)
	}

	ifMatch = 2
	retuned, err := e.declare.Handle(bg, coverInputWithIfMatch("S1", 4, 0, &ifMatch))
	if err != nil {
		t.Fatalf("retune the cover parameters: %v", err)
	}
	if retuned.Policy.TargetDaysOfCover != 4 || retuned.Policy.DemandWindowDays != policy.DefaultDemandWindowDays ||
		retuned.Policy.Version != 3 {
		t.Fatalf("got %+v, want 4/7 at v3", retuned.Policy)
	}

	// And back: a MIN_MAX redeclaration over a DEMAND_COVER policy.
	ifMatch = 3
	back, err := e.declare.Handle(bg, usecases.DeclarePolicyInput{SiteID: "S1", SKU: "SKU-1", MinQty: 2, MaxQty: 40, Multiple: 6, IfMatch: &ifMatch})
	if err != nil {
		t.Fatalf("switch back to MIN_MAX: %v", err)
	}
	if back.Policy.Kind != "" || back.Policy.MaxQty != 40 || back.Policy.Version != 4 {
		t.Fatalf("got %+v, want MIN_MAX at v4", back.Policy)
	}
}

func TestDeclareDemandCoverInputErrors(t *testing.T) {
	cases := []struct {
		name string
		in   usecases.DeclarePolicyInput
		want error
	}{
		{"bounds typed", usecases.DeclarePolicyInput{SiteID: "S1", SKU: "SKU-1", Kind: policy.KindDemandCover, MinQty: 1, MaxQty: 9}, policy.ErrCoverHasBounds},
		{"multiple typed", usecases.DeclarePolicyInput{SiteID: "S1", SKU: "SKU-1", Kind: policy.KindDemandCover, Multiple: 6}, policy.ErrCoverHasBounds},
		{"pack derived", usecases.DeclarePolicyInput{SiteID: "S1", SKU: "SKU-1", Kind: policy.KindDemandCover, Source: policy.SourcePackDerived}, policy.ErrInvalidSource},
		{"a negative target", coverInput("S1", -1, 7), policy.ErrInvalidCoverParams},
		{"a zero window", coverInput("S1", 3, -1), policy.ErrInvalidCoverParams},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newPackEnv()
			if _, err := e.declare.Handle(bg, tc.in); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if len(e.log.Declarations()) != 0 {
				t.Fatal("a rejected declaration must publish nothing")
			}
		})
	}
}

func TestDeclareDemandCoverIfMatchRules(t *testing.T) {
	e := newPackEnv()
	if _, err := e.declare.Handle(bg, coverInput("S1", 0, 0)); err != nil {
		t.Fatalf("declare: %v", err)
	}
	stale := int64(7)
	if _, err := e.declare.Handle(bg, coverInputWithIfMatch("S1", 0, 0, &stale)); !errors.Is(err, repository.ErrConcurrentModification) {
		t.Fatalf("stale If-Match: %v, want ErrConcurrentModification", err)
	}
	// Without If-Match an existing policy is policy-already-exists, exactly as
	// a MIN_MAX declaration.
	if _, err := e.declare.Handle(bg, coverInput("S1", 0, 0)); !errors.Is(err, repository.ErrPolicyAlreadyExists) {
		t.Fatalf("recreate: %v, want ErrPolicyAlreadyExists", err)
	}
}

func coverInputWithIfMatch(site string, target, window int64, ifMatch *int64) usecases.DeclarePolicyInput {
	in := coverInput(site, target, window)
	in.IfMatch = ifMatch
	return in
}
