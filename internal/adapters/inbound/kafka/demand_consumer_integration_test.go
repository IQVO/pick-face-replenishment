//go:build integration

package kafka_test

import (
	"context"
	"testing"
	"time"

	kafkaconsumer "github.com/claudioed/pick-face-replenishment/internal/adapters/inbound/kafka"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
	"github.com/claudioed/pick-face-replenishment/internal/testing/kafkatest"
)

// demandScript is the whole order-management topic of the test, in order:
//
//  1. d-1: ord-1 line 1 ACTIVE for 6 units (the demand appears at S1)
//  2. d-1 again with ANOTHER payload (9 units): deduped on the id
//  3. d-2: ord-1 line 2 ACTIVE for 4 units
//  4. d-3: ord-1 line 2 REMOVED (its 4 units leave the rate)
//  5. an OrderAllocated of the same topic: ignored
//  6. a poison demand (a zero line number): dead-lettered
//  7. d-4: ord-2 line 1 ACTIVE for 5 units at another site
func demandScript() (messages []kafkatest.Message, poison []byte) {
	poison = demandMsg("d-poison", "ord-1", 0, "S1", "SKU-1", 6, "ACTIVE")
	messages = keyed("ord-1/line/1",
		demandMsg("d-1", "ord-1", 1, "S1", "SKU-1", 6, "ACTIVE"),
		demandMsg("d-1", "ord-1", 1, "S1", "SKU-1", 9, "ACTIVE"),
	)
	messages = append(messages,
		keyed("ord-1/line/2",
			demandMsg("d-2", "ord-1", 2, "S1", "SKU-1", 4, "ACTIVE"),
			demandMsg("d-3", "ord-1", 2, "S1", "SKU-1", 4, "REMOVED"),
		)...,
	)
	messages = append(messages,
		kafkatest.Message{Key: "ord-1", Value: ce("d-order", "/warehouse/order-management", typeOrderAll, "ord-1",
			"urn:warehouse:order-management:events:OrderAllocated:v1", `{"order_id":"ord-1"}`)},
		kafkatest.Message{Key: "ord-1/line/0", Value: poison},
	)
	messages = append(messages, keyed("ord-2/line/1",
		demandMsg("d-4", "ord-2", 1, "S2", "SKU-1", 5, "ACTIVE"),
	)...)
	return messages, poison
}

// TestDemandConsumer_RealKafkaAndPostgres: one line's ACTIVE then REMOVED and
// a second line's ACTIVE leave net 6 units at S1 (the duplicate id, the
// foreign type and the poison message change nothing and are committed past);
// the rate reads the trailing window over real Postgres, and the poison
// message is the only one on the dead-letter topic.
func TestDemandConsumer_RealKafkaAndPostgres(t *testing.T) {
	ctx := context.Background()
	w := newPGWorld(t)

	topic, dlq := newTopic(t, kafkaconsumer.DemandTopic)
	messages, poison := demandScript()
	kafkatest.Produce(t, topic, messages...)

	group := groupFor("demand", topic)
	demand := &usecases.ApplyDemand{Intake: w.intake(), Demand: w.demand, Eval: w.eval()}
	runConsumer(t, kafkaconsumer.NewDemandConsumerForTopic(kafkatest.Brokers(t), topic, group, demand, itLogger(t)))

	at := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	eventually(t, "the S2 demand line", func() bool {
		n, err := w.demand.NetUnits(ctx, "S2", "SKU-1", 7, at)
		return err == nil && n == 5
	})
	assertDemandOutcome(t, w, at)
	assertCommittedPast(t, group, topic, int64(len(messages)))
	assertDeadLettered(t, topic, dlq, poison)
}

func assertDemandOutcome(t *testing.T, w *pgWorld, at time.Time) {
	t.Helper()
	ctx := context.Background()
	if n, err := w.demand.NetUnits(ctx, "S1", "SKU-1", 7, at); err != nil || n != 6 {
		t.Fatalf("S1 net units = %d, %v; want 6 (6 added, 4 added then removed)", n, err)
	}
	if n, _ := w.demand.NetUnits(ctx, "S1", "SKU-1", 7, at.Add(-24*time.Hour)); n != 0 {
		t.Fatalf("net units a day earlier = %d, want 0 (the facts were not there yet)", n)
	}
	// The line copy holds the last fact of each line: line 1's 6 ACTIVE (the
	// replayed id must not have applied 9), line 2's REMOVED.
	if n := w.count("site_sku_demand_lines"); n != 3 {
		t.Fatalf("demand lines = %d, want 3 (ord-1 line 1, ord-1 line 2, ord-2 line 1)", n)
	}
	if n := w.count("site_sku_demand_history"); n != 4 {
		t.Fatalf("demand history rows = %d, want 4: the replayed id must not have written a delta", n)
	}
	// d-1, d-2, d-3, d-4: the replay, the foreign type and the poison message
	// claim nothing.
	if n := processedRows(w); n != 4 {
		t.Fatalf("processed_events rows = %d, want 4", n)
	}
}
