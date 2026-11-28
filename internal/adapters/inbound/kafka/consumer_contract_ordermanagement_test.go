package kafka_test

// Event consumer contract tests (E1-E4) for the order-management demand edge
// (ADR 0015): this repo's demand consumer subscribes to
// warehouse.order-management.events (kafkaconsumer.DemandTopic — the topic
// constant its reader config wires) and acts ONLY on
// SiteSkuDemandChanged. The contract is the PINNED copy of
// order-management's apis/asyncapi.yaml
// (testdata/order-management.asyncapi.yaml, registered in
// contracts/pinned.json; the pinned-contracts CI job fails when the copy
// drifts from IQVO/order-management@develop).
//
// Golden fixtures are the producer spec's OWN examples (its ADR 0035/0044
// shapes, snake_case keys), so the consumer DTO reading anything else fails
// here as a failed golden apply.

import (
	"strings"
	"testing"
	"time"

	kafkaconsumer "github.com/claudioed/pick-face-replenishment/internal/adapters/inbound/kafka"
	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
)

// orderManagementGoldenExamples returns the pinned spec's own examples for
// the SiteSkuDemandChanged message.
func orderManagementGoldenExamples(t *testing.T) []pinnedExample {
	t.Helper()
	doc := loadPinnedAsyncAPI(t, pinnedOrderManagementSpec)
	msg := doc.message(t, "SiteSkuDemandChangedIntegration")
	if len(msg.Examples) == 0 {
		t.Fatalf("pinned order-management spec documents SiteSkuDemandChanged without examples")
	}
	return msg.Examples
}

// E1: the topic the reader config subscribes to (DemandTopic) is documented
// by the producer's pinned spec as a 'subscribe:' channel, and the message
// list on that channel documents the one CloudEvents type the demand
// consumer routes on.
func TestPinnedAsyncAPICoversSubscriptions_OrderManagementEvents(t *testing.T) {
	doc := loadPinnedAsyncAPI(t, pinnedOrderManagementSpec)
	documented := doc.documentedTypes(t, kafkaconsumer.DemandTopic)

	if _, ok := documented[kafkaconsumer.TypeSiteSkuDemandChanged]; !ok {
		t.Errorf("pinned order-management spec does not document %s on %s (documented: %v)",
			kafkaconsumer.TypeSiteSkuDemandChanged, kafkaconsumer.DemandTopic, documented)
	}
	// The topic's other messages exist but must not be routed on: the
	// consumer's handler map has exactly one entry.
	if n := len(kafkaconsumer.DemandHandlers(nil, nil)); n != 1 {
		t.Errorf("the demand consumer routes %d types, want exactly 1 (SiteSkuDemandChanged)", n)
	}
}

// goldenAt is an instant after every golden example's `time`, so a trailing
// window ending there counts the examples.
var goldenAt = time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)

// TestGoldenEventsDecode_OrderManagementDemand applies every golden
// SiteSkuDemandChanged example through the REAL decode and dispatch and
// asserts the local demand copy carries the wire's own facts: each line's
// demanded units and state, and the net units of the trailing window equal
// to the sum of the ACTIVE examples minus the REMOVED ones, per site.
func TestGoldenEventsDecode_OrderManagementDemand(t *testing.T) {
	w := newWorld()
	c := w.demandConsumer()
	want := map[string]int64{} // site -> expected net units

	for _, ex := range orderManagementGoldenExamples(t) {
		t.Run(ex.Name, func(t *testing.T) {
			handle(t, c, goldenJSON(t, ex.Payload))
			data := goldenData(t, ex)
			site, _ := data["site_id"].(string)
			delta := numberOf(data["demanded_units"])
			if data["state"] == repository.DemandRemoved {
				want[site] -= delta
			} else {
				want[site] += delta
			}
		})
	}

	for site, net := range want {
		if got, err := w.demand.NetUnits(bg, site, "SKU-TOY-0042", 7, goldenAt); err != nil || got != net {
			t.Errorf("site %s net units = %d, %v; want the golden sum %d", site, got, err, net)
		}
	}

	// A redelivery of the first golden example applies nothing more.
	first := orderManagementGoldenExamples(t)[0]
	handle(t, c, goldenJSON(t, first.Payload))
	if !strings.Contains(w.logs.String(), "outcome=duplicate") {
		t.Fatalf("the replay must be logged as a duplicate:\n%s", w.logs.String())
	}
}

// E3: the envelope contract: every golden fixture carries the
// fleet-mandatory CloudEvents 1.0 envelope with the producer's source and
// dataschema.
func TestCloudEventsEnvelopeInvariants_OrderManagement(t *testing.T) {
	doc := loadPinnedAsyncAPI(t, pinnedOrderManagementSpec)
	for _, ex := range orderManagementGoldenExamples(t) {
		assertGoldenEnvelope(t, ex.Name, goldenJSON(t, ex.Payload), "/warehouse/order-management",
			"urn:warehouse:order-management:events:SiteSkuDemandChanged:v1")
	}
	if doc.DefaultContentType != "application/cloudevents+json" {
		t.Errorf("pinned spec defaultContentType %q, want application/cloudevents+json", doc.DefaultContentType)
	}
}

// E4: unknown ADDITIVE attributes in data must not change the apply; an
// unknown event TYPE on the shared topic is silently skipped; a
// non-CloudEvent message is skipped with a WARN.
func TestUnknownAttributesTolerated_OrderManagement(t *testing.T) {
	golden := clonePayload(orderManagementGoldenExamples(t)[0].Payload)

	tolerant := clonePayload(golden)
	tolerant["id"] = "golden-om-tolerant-1" // fresh id: a perturbed clone never reuses a claimed id
	data := tolerant["data"].(map[string]any)
	data["future_additive_field"] = "unknown-to-this-consumer"
	data["nested_extension"] = map[string]any{"deep": []any{1, "two"}}

	w := newWorld()
	c := w.demandConsumer()
	handle(t, c, goldenJSON(t, tolerant))
	site, _ := data["site_id"].(string)
	if got, _ := w.demand.NetUnits(bg, site, "SKU-TOY-0042", 7, goldenAt); got != numberOf(data["demanded_units"]) {
		t.Fatalf("unknown data attributes changed the apply: net units = %d, want %d", got, numberOf(data["demanded_units"]))
	}

	unknownType := clonePayload(golden)
	unknownType["id"] = "golden-om-unknown-type-1"
	unknownType["type"] = "com.warehouse.wes.order-management.order.OrderRepromised"
	handle(t, c, goldenJSON(t, unknownType)) // must be skipped silently, not an error
	if strings.Contains(w.logs.String(), "OrderRepromised") {
		t.Fatalf("an unknown type must be ignored silently:\n%s", w.logs.String())
	}
	if got, _ := w.demand.NetUnits(bg, site, "SKU-TOY-0042", 7, goldenAt); got != numberOf(data["demanded_units"]) {
		t.Fatalf("an unknown type must not touch the copy: net units = %d", got)
	}

	flat := []byte(`{"event_id":"e-flat","event_type":"SiteSkuDemandChanged","site_id":"` + site + `"}`)
	handle(t, c, flat) // not a CloudEvent: skipped with a WARN, committed past
	if !strings.Contains(w.logs.String(), "not a valid CloudEvent") {
		t.Fatalf("the flat envelope must be skipped with a WARN:\n%s", w.logs.String())
	}
}
