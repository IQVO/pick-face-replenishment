package packlevel_test

import (
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/domain/packlevel"
)

var propFrom = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

func drawLevel(t *rapid.T) packlevel.PackLevel {
	p, err := packlevel.New("SKU-1", "CASE", "GTIN-1", rapid.Int64Range(1, 24).Draw(t, "units"),
		propFrom, rapid.Int64Range(1, 5).Draw(t, "version"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p
}

// TestRetireAppliesOnlyToTheSameGTINWithANewerVersionProp: Retire changes the level iff
// the GTIN matches and the version is strictly greater; then the level is open until, not
// including, the end date and carries the new version; otherwise it comes back unchanged.
func TestRetireAppliesOnlyToTheSameGTINWithANewerVersionProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := drawLevel(t)
		gtin := rapid.SampledFrom([]string{"GTIN-1", "GTIN-2"}).Draw(t, "gtin")
		version := rapid.Int64Range(0, 8).Draw(t, "version")
		end := propFrom.Add(time.Duration(rapid.Int64Range(1, 1000).Draw(t, "hours")) * time.Hour)
		got, applied := p.Retire(gtin, end, version)
		if want := gtin == p.GTIN && version > p.Version; applied != want {
			t.Fatalf("Retire(%s, v%d) on %s v%d: applied=%v, want %v", gtin, version, p.GTIN, p.Version, applied, want)
		}
		if !applied {
			if got.GTIN != p.GTIN || got.Version != p.Version || got.EffectiveTo != nil {
				t.Fatalf("a refused Retire changed the level: %+v", got)
			}
			return
		}
		if got.Version != version || got.EffectiveTo == nil || !got.EffectiveTo.Equal(end) {
			t.Fatalf("retired level %+v", got)
		}
		if !got.ActiveAt(end.Add(-time.Nanosecond)) || got.ActiveAt(end) || got.ActiveAt(propFrom.Add(-time.Nanosecond)) {
			t.Fatalf("activity window wrong around %v", end)
		}
		if p.EffectiveTo != nil {
			t.Fatalf("Retire mutated the receiver")
		}
	})
}

// TestSupersedesIsAStrictOrderProp: a newer version supersedes an older one, never the
// reverse and never itself, so a replayed or late message changes nothing.
func TestSupersedesIsAStrictOrderProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a, b := drawLevel(t), drawLevel(t)
		if a.Supersedes(a) {
			t.Fatalf("a level supersedes itself")
		}
		if a.Supersedes(b) && b.Supersedes(a) {
			t.Fatalf("versions %d and %d supersede each other", a.Version, b.Version)
		}
		if a.Supersedes(b) != (a.Version > b.Version) {
			t.Fatalf("Supersedes disagrees with the version order")
		}
		if !a.Supersedes(packlevel.PackLevel{}) {
			t.Fatalf("nothing stored must be superseded by any level")
		}
	})
}

// TestNewAcceptsExactlyValidLevelsProp: New succeeds iff every rule holds, and an
// accepted level is stored in UTC.
func TestNewAcceptsExactlyValidLevelsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sku := rapid.SampledFrom([]string{"", " ", "SKU-1"}).Draw(t, "sku")
		level := rapid.SampledFrom([]string{"EACH", "INNER", "CASE", "PALLET", "", "case", "BOX"}).Draw(t, "level")
		gtin := rapid.SampledFrom([]string{"", "\u2003", "G-1"}).Draw(t, "gtin")
		units := rapid.Int64Range(-1, 5).Draw(t, "units")
		version := rapid.Int64Range(-1, 3).Draw(t, "version")
		from := propFrom.In(time.FixedZone("X", 3*3600))
		p, err := packlevel.New(sku, level, gtin, units, from, version)
		okLevel := level == "EACH" || level == "INNER" || level == "CASE" || level == "PALLET"
		want := sku == "SKU-1" && okLevel && gtin == "G-1" && units >= 1 && version >= 1
		if (err == nil) != want {
			t.Fatalf("New(%q,%q,%q,%d,v%d): err=%v, want success=%v", sku, level, gtin, units, version, err, want)
		}
		if err == nil && (p.EffectiveFrom.Location() != time.UTC || !p.EffectiveFrom.Equal(from)) {
			t.Fatalf("EffectiveFrom %v not the same instant in UTC", p.EffectiveFrom)
		}
	})
}
