package kafka_test

// Event consumer contract tests for two properties of the BinStockLevelChanged
// edge that the producer's pinned spec states in prose rather than in an
// example: levels of seller-owned stock (`owner_ref` present) are their own
// per-owner series and must not overwrite the fleet level this service
// detects on, and an operator resync (reason RESYNC) is an ordinary absolute
// level, so it fills a bin this service has never seen.
//
// Both fixtures are ADAPTED clones of the pinned spec's own example (site and
// bins rewritten to the seeded world, fresh CloudEvents ids). The RESYNC
// fixture is decoder-level: the pinned spec's reason enum does not list
// RESYNC yet, and the spec says consumers ignore reasons they do not know, so
// the clone is not validated against that enum.

import (
	"slices"
	"strings"
	"testing"

	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

// binLevelClone clones the first pinned BinStockLevelChanged example onto the
// seeded world: site S1, SKU-1, the given bin, levels, version and reason.
func binLevelClone(t *testing.T, id, bin string, onHand, version int, reason string) map[string]any {
	t.Helper()
	clone := clonePayload(inventoryGoldenExamples(t, "BinStockLevelChanged")[0].Payload)
	clone["id"], clone["subject"] = id, bin+":SKU-1"
	data := clone["data"].(map[string]any)
	data["site_code"], data["bin"], data["sku"] = "S1", bin, "SKU-1"
	data["on_hand"], data["reserved"], data["version"], data["reason"] = onHand, 0, version, reason
	return clone
}

// faceView is what GET /pick-faces reports for F-01.
func faceView(t *testing.T, w *world) usecases.PickFaceView {
	t.Helper()
	page, err := (&usecases.ListPickFaces{Eval: w.eval()}).Handle(bg, usecases.PickFaceQuery{SiteID: "S1"})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("pick faces = %+v, %v; want exactly F-01", page.Items, err)
	}
	return page.Items[0]
}

func assertLevel(t *testing.T, w *world, bin string, onHand, version int64) {
	t.Helper()
	l, err := w.read.BinLevel(bg, "S1", bin, "SKU-1")
	if err != nil || l.OnHand != onHand || l.Version != version {
		t.Fatalf("level of %s = %+v, %v; want on_hand %d version %d", bin, l, err, onHand, version)
	}
}

func assertEvents(t *testing.T, w *world, want ...string) {
	t.Helper()
	if got := w.log.Names(); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// A resync level of a reserve bin never seen turns a NO_SOURCE face into a
// BELOW_MIN face with one request; a lower version of the same pair is stale.
// The reserve holds 2 units, so the request (capped at the source's usable
// stock) still leaves the projected level, 8 + 2, at or below the minimum 10:
// the face reads BELOW_MIN with its open request instead of OK.
func TestGoldenBinLevelResync_FillsAnUnknownReserveBin(t *testing.T) {
	w := newWorld()
	w.seedFace(t)
	c := w.inventoryConsumer()

	handle(t, c, belowMin("e-face-low", 2)) // F-01 at 8 under min 10, R-01 unknown
	assertEvents(t, w)
	if got := faceView(t, w); got.Status != usecases.StatusNoSource || got.OpenRequestID != "" {
		t.Fatalf("face before the resync = %+v, want %s and no request", got, usecases.StatusNoSource)
	}

	handle(t, c, goldenJSON(t, binLevelClone(t, "golden-resync-1", "R-01", 2, 4, "RESYNC")))
	assertLevel(t, w, "R-01", 2, 4)
	assertEvents(t, w, "ReplenishmentRequested")
	id := w.openRequestID(t)
	if got := faceView(t, w); got.Status != usecases.StatusBelowMin || got.OpenRequestID != id {
		t.Fatalf("face after the resync = %+v, want %s with request %s", got, usecases.StatusBelowMin, id)
	}

	handle(t, c, goldenJSON(t, binLevelClone(t, "golden-resync-older", "R-01", 0, 3, "RESYNC")))
	if !strings.Contains(w.logs.String(), "outcome=stale") {
		t.Fatalf("the lower version must be logged as stale:\n%s", w.logs.String())
	}
	assertLevel(t, w, "R-01", 2, 4)
	assertEvents(t, w, "ReplenishmentRequested")
}

// A seller's level (owner_ref present, its own version series) changes
// nothing: it neither fills the fleet level nor blocks the next fleet version
// that is lower than the seller's.
func TestGoldenBinLevelOfASellerIsNotTheFleetLevel(t *testing.T) {
	w := newWorld()
	w.seed(t)
	c := w.inventoryConsumer()

	seller := binLevelClone(t, "golden-seller-face", "F-01", 8, 9, "PICK")
	seller["data"].(map[string]any)["owner_ref"] = "seller-a"
	handle(t, c, goldenJSON(t, seller))
	sellerReserve := binLevelClone(t, "golden-seller-reserve", "R-01", 0, 7, "PICK")
	sellerReserve["data"].(map[string]any)["owner_ref"] = "seller-a"
	handle(t, c, goldenJSON(t, sellerReserve))

	if n := strings.Count(w.logs.String(), "outcome=ignored"); n != 2 {
		t.Fatalf("seller levels logged ignored %d times, want 2:\n%s", n, w.logs.String())
	}
	assertLevel(t, w, "F-01", 0, 0)
	assertLevel(t, w, "R-01", 100, 1)
	assertEvents(t, w)

	handle(t, c, goldenJSON(t, binLevelClone(t, "golden-fleet-face", "F-01", 8, 2, "PICK")))
	assertLevel(t, w, "F-01", 8, 2)
	assertEvents(t, w, "ReplenishmentRequested")
}

// A level whose version equals the stored one is stale, the same as a lower
// one: a RESYNC of an already-applied version changes nothing and raises
// nothing.
func TestGoldenBinLevelResync_EqualVersionIsStale(t *testing.T) {
	w := newWorld()
	w.seedFace(t)
	c := w.inventoryConsumer()

	handle(t, c, belowMin("e-face-low", 2))
	handle(t, c, goldenJSON(t, binLevelClone(t, "golden-resync-1", "R-01", 2, 4, "RESYNC")))
	handle(t, c, goldenJSON(t, binLevelClone(t, "golden-resync-same", "R-01", 0, 4, "RESYNC")))

	if n := strings.Count(w.logs.String(), "outcome=stale"); n != 1 {
		t.Fatalf("equal version logged stale %d times, want 1:\n%s", n, w.logs.String())
	}
	assertLevel(t, w, "R-01", 2, 4)
	assertEvents(t, w, "ReplenishmentRequested")
}

// An explicit empty owner_ref is fleet stock, the same as an absent one.
func TestGoldenBinLevelWithAnEmptyOwnerIsFleet(t *testing.T) {
	w := newWorld()
	w.seed(t)
	c := w.inventoryConsumer()

	fleet := binLevelClone(t, "golden-fleet-empty-owner", "F-01", 8, 2, "PICK")
	fleet["data"].(map[string]any)["owner_ref"] = ""
	handle(t, c, goldenJSON(t, fleet))

	assertLevel(t, w, "F-01", 8, 2)
	assertEvents(t, w, "ReplenishmentRequested")
}
