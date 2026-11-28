package policy

import (
	"errors"
	"testing"
	"time"
)

// newCover is a valid DEMAND_COVER declaration for the tests.
func newCover(target, window int64) (Policy, error) {
	return NewDemandCover("S1", "SKU-1", target, window)
}

func TestNewDemandCover(t *testing.T) {
	p, err := newCover(3, 7)
	if err != nil {
		t.Fatalf("NewDemandCover: %v", err)
	}
	if p.Kind != KindDemandCover {
		t.Fatalf("kind = %q, want DEMAND_COVER", p.Kind)
	}
	if p.TargetDaysOfCover != 3 || p.DemandWindowDays != 7 {
		t.Fatalf("cover params = %d/%d, want 3/7", p.TargetDaysOfCover, p.DemandWindowDays)
	}
	if p.MinQty != 0 || p.MaxQty != 1 || p.Multiple != 1 {
		t.Fatalf("MIN_MAX sentinels = %d/%d/%d, want 0/1/1", p.MinQty, p.MaxQty, p.Multiple)
	}
	if p.Version != 1 || p.Source != SourceDeclared || p.Stale {
		t.Fatalf("version/source/stale = %d/%s/%t, want 1/DECLARED/false", p.Version, p.Source, p.Stale)
	}
}

func TestDemandCoverDefaults(t *testing.T) {
	for name, tc := range map[string]struct{ target, window, wantT, wantW int64 }{
		"both default":      {0, 0, DefaultTargetDaysOfCover, DefaultDemandWindowDays},
		"target default":    {0, 14, DefaultTargetDaysOfCover, 14},
		"window default":    {5, 0, 5, DefaultDemandWindowDays},
		"nothing defaulted": {5, 14, 5, 14},
	} {
		p, err := newCover(tc.target, tc.window)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p.TargetDaysOfCover != tc.wantT || p.DemandWindowDays != tc.wantW {
			t.Errorf("%s: cover params = %d/%d, want %d/%d", name, p.TargetDaysOfCover, p.DemandWindowDays, tc.wantT, tc.wantW)
		}
	}
}

func TestDemandCoverAcceptsTheOneDayBoundary(t *testing.T) {
	// The smallest legal parameters: one day of cover over a one-day window.
	p, err := newCover(1, 1)
	if err != nil {
		t.Fatalf("a one-day target over a one-day window must be valid: %v", err)
	}
	if p.TargetDaysOfCover != 1 || p.DemandWindowDays != 1 {
		t.Fatalf("cover params = %d/%d, want 1/1", p.TargetDaysOfCover, p.DemandWindowDays)
	}
}

func TestDemandCoverValidation(t *testing.T) {
	cases := []struct {
		name            string
		target, window  int64
		min, max, multi int64
		source          Source
		stale           bool
		wantErr         error
	}{
		{name: "zero target", target: 0, window: 7, min: 0, max: 1, multi: 1, source: SourceDeclared, wantErr: ErrInvalidCoverParams},
		{name: "negative target", target: -1, window: 7, min: 0, max: 1, multi: 1, source: SourceDeclared, wantErr: ErrInvalidCoverParams},
		{name: "zero window", target: 3, window: 0, min: 0, max: 1, multi: 1, source: SourceDeclared, wantErr: ErrInvalidCoverParams},
		{name: "bounds typed", target: 3, window: 7, min: 1, max: 9, multi: 1, source: SourceDeclared, wantErr: ErrCoverHasBounds},
		{name: "multiple typed", target: 3, window: 7, min: 0, max: 1, multi: 6, source: SourceDeclared, wantErr: ErrCoverHasBounds},
		{name: "pack derived", target: 3, window: 7, min: 0, max: 1, multi: 1, source: SourcePackDerived, wantErr: ErrInvalidSource},
		{name: "stale", target: 3, window: 7, min: 0, max: 1, multi: 1, source: SourceDeclared, stale: true, wantErr: ErrInvalidSource},
	}
	for _, tc := range cases {
		p := Policy{
			SiteID: "S1", SKU: "SKU-1", MinQty: tc.min, MaxQty: tc.max, Multiple: tc.multi,
			Version: 1, Source: tc.source, Stale: tc.stale, Kind: KindDemandCover,
			TargetDaysOfCover: tc.target, DemandWindowDays: tc.window,
		}
		if err := p.validate(); !errors.Is(err, tc.wantErr) {
			t.Errorf("%s: validate() = %v, want %v", tc.name, err, tc.wantErr)
		}
	}
}

func TestDemandCoverBlankSiteAndSKU(t *testing.T) {
	if _, err := NewDemandCover("", "SKU-1", 3, 7); !errors.Is(err, ErrBlankSite) {
		t.Errorf("blank site: %v, want ErrBlankSite", err)
	}
	if _, err := NewDemandCover("S1", " ", 3, 7); !errors.Is(err, ErrBlankSKU) {
		t.Errorf("blank sku: %v, want ErrBlankSKU", err)
	}
}

func TestInvalidKindRejected(t *testing.T) {
	p := Policy{SiteID: "S1", SKU: "SKU-1", MinQty: 0, MaxQty: 9, Multiple: 1, Version: 1, Source: SourceDeclared, Kind: "DEMAND"}
	if err := p.validate(); !errors.Is(err, ErrInvalidKind) {
		t.Errorf("kind DEMAND: %v, want ErrInvalidKind", err)
	}
}

// In-process MIN_MAX values keep the legacy empty kind: only a persisted row
// (whose kind column defaults to MIN_MAX) and the DTO layer spell it out.
func TestEmptyKindIsMinMax(t *testing.T) {
	p, err := New("S1", "SKU-1", 0, 9, 1)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if p.Kind != "" {
		t.Fatalf("kind = %q, want the legacy empty kind", p.Kind)
	}
	p2, err := Restore("S1", "SKU-1", 0, 9, 1, 4)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if p2.Kind != "" {
		t.Fatalf("restored kind = %q, want the legacy empty kind", p2.Kind)
	}
}

func TestRestoreDemandCoverValidates(t *testing.T) {
	if _, err := RestoreDemandCover("S1", "SKU-1", 3, 7, 0); !errors.Is(err, ErrInvalidVersion) {
		t.Errorf("version 0: %v, want ErrInvalidVersion", err)
	}
	p, err := RestoreDemandCover("S1", "SKU-1", 0, 0, 5)
	if err != nil {
		t.Fatalf("RestoreDemandCover: %v", err)
	}
	if p.Version != 5 {
		t.Fatalf("version = %d, want 5", p.Version)
	}
	if p.TargetDaysOfCover != DefaultTargetDaysOfCover || p.DemandWindowDays != DefaultDemandWindowDays {
		t.Fatalf("defaults not applied: %d/%d", p.TargetDaysOfCover, p.DemandWindowDays)
	}
}

func TestWithCoverReplacesTheRuleAndBumpsTheVersion(t *testing.T) {
	mm, err := New("S1", "SKU-1", 2, 40, 6)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	dc, err := mm.WithCover(5, 14)
	if err != nil {
		t.Fatalf("WithCover: %v", err)
	}
	if dc.Kind != KindDemandCover || dc.Version != mm.Version+1 {
		t.Fatalf("kind/version = %s/%d, want DEMAND_COVER/%d", dc.Kind, dc.Version, mm.Version+1)
	}
	if dc.MinQty != 0 || dc.MaxQty != 1 || dc.Multiple != 1 || dc.Source != SourceDeclared {
		t.Fatalf("MIN_MAX fields not reset: %+v", dc)
	}
	if mm.Kind != "" || mm.MaxQty != 40 {
		t.Fatalf("the receiver changed: %+v", mm)
	}
	next, err := dc.WithCover(4, 0)
	if err != nil {
		t.Fatalf("WithCover on a cover policy: %v", err)
	}
	if next.TargetDaysOfCover != 4 || next.DemandWindowDays != DefaultDemandWindowDays || next.Version != dc.Version+1 {
		t.Fatalf("redeclaration = %d/%d v%d", next.TargetDaysOfCover, next.DemandWindowDays, next.Version)
	}
}

func TestCoverDeclaration(t *testing.T) {
	p, err := newCover(3, 7)
	if err != nil {
		t.Fatalf("newCover: %v", err)
	}
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d := p.Declaration(at)
	if d.Kind != KindDemandCover || d.TargetDaysOfCover != 3 || d.DemandWindowDays != 7 {
		t.Fatalf("declaration cover fields = %s %d/%d", d.Kind, d.TargetDaysOfCover, d.DemandWindowDays)
	}
	if d.Version != 1 || !d.DeclaredAt.Equal(at) {
		t.Fatalf("declaration version/time = %d/%s", d.Version, d.DeclaredAt)
	}
	mm, _ := New("S1", "SKU-1", 0, 9, 1)
	md := mm.Declaration(at)
	if md.Kind != "" || md.TargetDaysOfCover != 0 || md.DemandWindowDays != 0 {
		t.Fatalf("a MIN_MAX declaration carries cover fields: %+v", md)
	}
}
