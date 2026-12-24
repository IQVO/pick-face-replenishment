package packlevel_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/domain/packlevel"
)

// The model-based test of one slot of the local pack-level view (the CASE level of one
// SKU), driven the way the product-master consumer drives it: a declaration replaces the
// slot only when its version is greater (Supersedes), a retirement end-dates it only for
// the same GTIN with a greater version (Retire). The model is the GTIN, units, start, end
// and version as plain fields; expected values are written from them, never read back.

var declareFaults = []struct {
	name string
	want error
}{
	{"blankSKU", packlevel.ErrBlankSKU},
	{"badLevel", packlevel.ErrInvalidLevel},
	{"blankGTIN", packlevel.ErrBlankGTIN},
	{"unitsBelowOne", packlevel.ErrInvalidUnits},
	{"versionBelowOne", packlevel.ErrInvalidVersion},
}

type slotRecord struct {
	has     bool
	gtin    string
	units   int64
	from    time.Time
	to      *time.Time
	version int64
}

type slotHarness struct {
	cov  *modelCoverage
	cur  packlevel.PackLevel
	m    slotRecord
	base time.Time
}

var slotZone = time.FixedZone("BRT", -3*60*60)

// instant draws a time around the base, in UTC or in a -03:00 zone.
func (h *slotHarness) instant(t *rapid.T, label string) time.Time {
	at := h.base.Add(time.Duration(rapid.IntRange(0, 400).Draw(t, label)) * time.Hour)
	if rapid.Bool().Draw(t, label+"Zoned") {
		return at.In(slotZone)
	}
	return at
}

// version draws around the stored version: replays, the next one and jumps.
func (h *slotHarness) version(t *rapid.T, label string) int64 {
	v := h.m.version
	return rapid.SampledFrom([]int64{v - 1, v, v + 1, v + 1, v + rapid.Int64Range(2, 5).Draw(t, label+"Jump")}).Draw(t, label)
}

func (m slotRecord) expected() packlevel.PackLevel {
	if !m.has {
		return packlevel.PackLevel{}
	}
	return packlevel.PackLevel{SKU: "SKU-1", Level: packlevel.Case, GTIN: m.gtin, UnitsPerPack: m.units, EffectiveFrom: m.from, EffectiveTo: m.to, Version: m.version}
}

func (h *slotHarness) declare(t *rapid.T) {
	sku, level := "SKU-1", "CASE"
	gtin := rapid.SampledFrom([]string{"GTIN-1", "GTIN-2", "GTIN-3"}).Draw(t, "gtin")
	units := rapid.SampledFrom([]int64{1, rapid.Int64Range(1, 48).Draw(t, "unitsAny")}).Draw(t, "units")
	from := h.instant(t, "from")
	version := max(h.version(t, "declVersion"), 1)
	fault, want := "", error(nil)
	if rapid.IntRange(0, 3).Draw(t, "declFaulty") == 0 {
		f := declareFaults[rapid.IntRange(0, len(declareFaults)-1).Draw(t, "declFault")]
		fault, want = f.name, f.want
		breakDeclaration(t, fault, &sku, &level, &gtin, &units, &version)
	}
	incoming, err := packlevel.New(sku, level, gtin, units, from, version)
	if want != nil {
		if !errors.Is(err, want) || !reflect.DeepEqual(incoming, packlevel.PackLevel{}) {
			t.Fatalf("New breaking %s = (%+v, %v), want (zero, %v)", fault, incoming, err, want)
		}
		h.cov.ran("err:declare:" + fault)
		return
	}
	wantNew := packlevel.PackLevel{SKU: sku, Level: packlevel.Case, GTIN: gtin, UnitsPerPack: units, EffectiveFrom: from.UTC(), Version: version}
	if err != nil || !reflect.DeepEqual(incoming, wantNew) {
		t.Fatalf("New = (%+v, %v), want %+v", incoming, err, wantNew)
	}
	applies := version > h.m.version
	if got := incoming.Supersedes(h.cur); got != applies {
		t.Fatalf("v%d Supersedes stored v%d = %v, want %v", version, h.m.version, got, applies)
	}
	if !applies {
		h.cov.ran("stale:declare")
		return
	}
	switch {
	case !h.m.has:
		h.cov.ran("ok:declare:first")
	case h.m.to != nil:
		h.cov.ran("ok:declare:afterRetire")
	default:
		h.cov.ran("ok:declare:supersede")
	}
	h.cur = incoming
	h.m = slotRecord{has: true, gtin: gtin, units: units, from: from.UTC(), version: version}
}

// breakDeclaration makes a declaration break exactly the named rule.
func breakDeclaration(t *rapid.T, fault string, sku, level, gtin *string, units, version *int64) {
	switch fault {
	case "blankSKU":
		*sku = rapid.SampledFrom([]string{"", " ", "\u00a0"}).Draw(t, "blankSKU")
	case "badLevel":
		*level = rapid.SampledFrom([]string{"", "case", "BOX", "CASE "}).Draw(t, "badLevel")
	case "blankGTIN":
		*gtin = rapid.SampledFrom([]string{"", "\t"}).Draw(t, "blankGTIN")
	case "unitsBelowOne":
		*units = rapid.Int64Range(-1, 0).Draw(t, "unitsLow")
	case "versionBelowOne":
		*version = rapid.Int64Range(-1, 0).Draw(t, "versionLow")
	}
}

func (h *slotHarness) retire(t *rapid.T) {
	// A retirement always names a GTIN (the use case refuses an empty one before it reads
	// the slot), so an empty slot is only ever asked about a real GTIN.
	stored := h.m.gtin
	if !h.m.has {
		stored = "GTIN-2"
	}
	gtin := rapid.SampledFrom([]string{stored, stored, "GTIN-1", "GTIN-9"}).Draw(t, "retireGTIN")
	version := h.version(t, "retireVersion")
	end := h.instant(t, "to")
	got, applied := h.cur.Retire(gtin, end, version)
	want := h.m.has && gtin == h.m.gtin && version > h.m.version
	if applied != want {
		t.Fatalf("Retire(%s, v%d) on %+v: applied=%v, want %v", gtin, version, h.m, applied, want)
	}
	if !applied {
		if !reflect.DeepEqual(got, h.m.expected()) {
			t.Fatalf("a refused Retire returned %+v, want the slot unchanged %+v", got, h.m.expected())
		}
		switch {
		case !h.m.has:
			h.cov.ran("ignored:retire:empty")
		case gtin != h.m.gtin:
			h.cov.ran("ignored:retire:gtin")
		default:
			h.cov.ran("stale:retire:version")
		}
		return
	}
	h.cov.ran("ok:retire")
	h.cur = got
	stop := end.UTC()
	h.m.to, h.m.version = &stop, version
}

// observe asks ActiveAt at the boundaries of the stored interval and at random instants.
func (h *slotHarness) observe(t *rapid.T) {
	if !h.m.has {
		return
	}
	cands := []time.Time{h.m.from.Add(-time.Nanosecond), h.m.from, h.instant(t, "probe")}
	if h.m.to != nil {
		cands = append(cands, h.m.to.Add(-time.Nanosecond), *h.m.to)
	}
	at := rapid.SampledFrom(cands).Draw(t, "at")
	want := !at.Before(h.m.from) && (h.m.to == nil || at.Before(*h.m.to))
	if got := h.cur.ActiveAt(at); got != want {
		t.Fatalf("ActiveAt(%v) on %+v = %v, want %v", at, h.m, got, want)
	}
}

// check is the invariant: the stored slot equals the model and a version never regresses.
func (h *slotHarness) check(t *rapid.T) {
	if !reflect.DeepEqual(h.cur, h.m.expected()) {
		t.Fatalf("slot\n got %+v\nwant %+v", h.cur, h.m.expected())
	}
	switch {
	case !h.m.has:
		h.cov.reached("EMPTY")
	case h.m.to != nil:
		h.cov.reached("RETIRED")
	default:
		h.cov.reached("OPEN")
	}
}

func runSlotModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := &slotHarness{cov: cov, base: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)}
		t.Repeat(cov.wrap(map[string]func(*rapid.T){
			"declare": h.declare, "retire": h.retire, "observe": h.observe, "": h.check,
		}))
	})
}

// TestPackLevelSlotModelProp: any sequence of declarations (sometimes invalid, replayed or
// late), retirements (of the stored or another GTIN, older, equal or newer versions) and
// ActiveAt reads keeps the CASE slot equal to the model: an invalid declaration is the
// documented error and a zero level, only a strictly newer version replaces or end-dates
// the slot, a retirement of another GTIN changes nothing, a redeclaration reopens a
// retired level, stamps are stored in UTC and ActiveAt is [from, to).
func TestPackLevelSlotModelProp(t *testing.T) { runSlotModel(t, nil) }

// TestPackLevelSlotModelPropCoverage: at the default 100 checks every command runs, every
// accept/stale/ignore/refuse outcome happens and every slot state is reached.
func TestPackLevelSlotModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runSlotModel(t, cov)
	also := []string{"ok:declare:first", "ok:declare:supersede", "ok:declare:afterRetire", "stale:declare",
		"ok:retire", "ignored:retire:empty", "ignored:retire:gtin", "stale:retire:version"}
	for _, f := range declareFaults {
		also = append(also, "err:declare:"+f.name)
	}
	cov.require(t, also, []string{"EMPTY", "OPEN", "RETIRED"})
}
