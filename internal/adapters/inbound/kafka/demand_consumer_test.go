package kafka_test

import (
	"strings"
	"testing"
	"time"

	kafkaconsumer "github.com/claudioed/pick-face-replenishment/internal/adapters/inbound/kafka"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

// netAt reads the world's demand rate inputs at a fixed instant.
func netAt(t *testing.T, w *world, site, sku string, days int64, at time.Time) int64 {
	t.Helper()
	n, err := w.demand.NetUnits(bg, site, sku, days, at)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// atHour is a fixed instant in the fixtures' timeline (the events carry
// time 2026-10-17T09:00:00Z).
var atHour = time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)

func TestDemand_ActiveAndRemovedFeedTheCopyAndTheRate(t *testing.T) {
	w := newWorld()
	c := w.demandConsumer()

	handle(t, c, demandMsg("e1", "ord-1", 1, "S1", "SKU-1", 6, "ACTIVE"))
	handle(t, c, demandMsg("e2", "ord-1", 2, "S1", "SKU-1", 4, "ACTIVE"))
	handle(t, c, demandMsg("e3", "ord-1", 2, "S1", "SKU-1", 4, "REMOVED"))

	if got := netAt(t, w, "S1", "SKU-1", 7, atHour); got != 6 {
		t.Fatalf("net units = %d, want 6 (one line active, one removed)", got)
	}
	if got := netAt(t, w, "S2", "SKU-1", 7, atHour); got != 0 {
		t.Fatalf("another site's net units = %d, want 0", got)
	}
	// The events' time is 09:00; a window ending before it counts nothing.
	if got := netAt(t, w, "S1", "SKU-1", 7, time.Date(2026, 10, 17, 8, 0, 0, 0, time.UTC)); got != 0 {
		t.Fatalf("net units before the facts = %d, want 0", got)
	}
	// The trailing window drops facts older than it: a 7-day window ending
	// more than 7 days after the facts counts nothing.
	facts := time.Date(2026, 10, 17, 9, 0, 0, 0, time.UTC)
	if got := netAt(t, w, "S1", "SKU-1", 7, facts.Add(7*24*time.Hour+time.Second)); got != 0 {
		t.Fatalf("net units after the window = %d, want 0", got)
	}
}

func TestDemand_RemovedMoreThanAddedClampsAtZero(t *testing.T) {
	w := newWorld()
	c := w.demandConsumer()

	handle(t, c, demandMsg("e1", "ord-1", 3, "S1", "SKU-9", 5, "ACTIVE"))
	handle(t, c, demandMsg("e2", "ord-1", 3, "S1", "SKU-9", 5, "REMOVED"))

	if got := netAt(t, w, "S1", "SKU-9", 7, atHour); got != 0 {
		t.Fatalf("net units = %d, want 0 (clamped, never negative)", got)
	}
}

func TestDemand_ReplayedEventIsAppliedOnce(t *testing.T) {
	w := newWorld()
	c := w.demandConsumer()

	handle(t, c, demandMsg("e1", "ord-1", 1, "S1", "SKU-1", 6, "ACTIVE"))
	handle(t, c, demandMsg("e1", "ord-1", 1, "S1", "SKU-1", 9, "ACTIVE")) // same id: skipped

	if got := netAt(t, w, "S1", "SKU-1", 7, atHour); got != 6 {
		t.Fatalf("net units = %d, want 6: the replay must not double-count", got)
	}
	if !strings.Contains(w.logs.String(), "outcome=duplicate") {
		t.Fatalf("the replay must be logged as a duplicate:\n%s", w.logs.String())
	}
}

func TestDemand_AMalformedOrInvalidPayloadIsDeterministicallySkipped(t *testing.T) {
	for name, msg := range map[string][]byte{
		"a non-positive line number": demandMsg("e1", "ord-1", 0, "S1", "SKU-1", 6, "ACTIVE"),
		"a non-positive quantity":    demandMsg("e1", "ord-1", 1, "S1", "SKU-1", 0, "ACTIVE"),
		"an unknown state":           demandMsg("e1", "ord-1", 1, "S1", "SKU-1", 6, "PENDING"),
		"a missing assignment regime": ce("e1", "/warehouse/order-management", typeDemand, "ord-1/line/1",
			"urn:warehouse:order-management:events:SiteSkuDemandChanged:v1",
			`{"source_order_id":"ord-1","line_no":1,"site_id":"S1","sku":"SKU-1","demanded_units":6,"due_at":"2026-11-28T18:00:00Z","state":"ACTIVE"}`),
		"a malformed json body": ce("e1", "/warehouse/order-management", typeDemand, "ord-1/line/1",
			"urn:warehouse:order-management:events:SiteSkuDemandChanged:v1", `{"sku":`),
	} {
		w := newWorld()
		c := w.demandConsumer()
		handle(t, c, msg)
		if got := netAt(t, w, "S1", "SKU-1", 7, atHour); got != 0 {
			t.Errorf("%s: net units = %d, want 0", name, got)
		}
	}
}

func TestDemand_OtherTypesAreIgnored(t *testing.T) {
	w := newWorld()
	c := w.demandConsumer()

	handle(t, c, demandMsg("e1", "ord-1", 1, "S1", "SKU-1", 6, "ACTIVE"))
	handle(t, c, ce("e2", "/warehouse/order-management", typeOrderAll, "ord-1",
		"urn:warehouse:order-management:events:OrderAllocated:v1", `{"order_id":"ord-1"}`))

	if got := netAt(t, w, "S1", "SKU-1", 7, atHour); got != 6 {
		t.Fatalf("net units = %d, want 6: an OrderAllocated must be ignored", got)
	}
	if strings.Contains(w.logs.String(), "outcome=applied") {
		count := strings.Count(w.logs.String(), "outcome=applied")
		if count != 1 {
			t.Fatalf("%d applied outcomes, want exactly 1:\n%s", count, w.logs.String())
		}
	}
}

func TestDemand_ConstructorBuildsTheConsumerWithoutDialling(t *testing.T) {
	w := newWorld()
	c := kafkaconsumer.NewDemandConsumer([]string{"127.0.0.1:1"}, "dem-g",
		&usecases.ApplyDemand{Intake: w.intake(), Demand: w.demand, Eval: w.eval()}, w.logger())
	if c.Topic != kafkaconsumer.DemandTopic || c.Name != "demand consumer" {
		t.Fatalf("consumer = %s on %s", c.Name, c.Topic)
	}
	if _, ok := c.Handlers[typeDemand]; !ok {
		t.Fatalf("the demand consumer has no handler for %s", typeDemand)
	}
}
