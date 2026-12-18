package kafka_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	kafkago "github.com/segmentio/kafka-go"

	kafkaconsumer "github.com/claudioed/pick-face-replenishment/internal/adapters/inbound/kafka"
)

// fuzzedEventTypes are the CloudEvents types the four consumers dispatch on, the
// four analytics types, and one nobody handles. The fuzzer picks one by index so a
// mutated payload reaches every decode path, not just the "unknown type" return.
var fuzzedEventTypes = []string{
	kafkaconsumer.TypeBinStockLevelChanged,
	kafkaconsumer.TypeStockRelocated,
	kafkaconsumer.TypeSlotPlanApproved,
	kafkaconsumer.TypeZoneRegistered,
	kafkaconsumer.TypeLocationSlotRegistered,
	kafkaconsumer.TypeLocationSlotDecommissioned,
	kafkaconsumer.TypeProductPackLevelDeclared,
	kafkaconsumer.TypeProductPackLevelRetired,
	kafkaconsumer.TypeSiteSkuDemandChanged,
	"com.warehouse.wms.pick-face-replenishment.replenishment.ReplenishmentRequested",
	"com.warehouse.wms.pick-face-replenishment.replenishment.ReplenishmentCompleted",
	"com.warehouse.wms.pick-face-replenishment.replenishment.ReplenishmentCancelled",
	"com.warehouse.wms.pick-face-replenishment.policy.ReplenishmentPolicyDeclared",
	"com.warehouse.wms.somebody.else.Unrelated",
}

// fuzzCloudEvent wraps data in a well-formed CloudEvents 1.0 envelope. Data that is
// not JSON travels as a JSON string, so the envelope itself is always valid.
func fuzzCloudEvent(id, typ, subject string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/fuzz", "type": typ, "subject": subject,
		"time": "2026-10-08T14:00:00Z", "datacontenttype": "application/json",
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

type fuzzedHandler struct {
	name   string
	handle func(context.Context, []byte) error
}

// fuzzedHandlers builds, over a freshly seeded in-memory world, every consumer the way
// production builds them: a dead-letter writer set and DeadLetterInvalid on. The
// memory adapters never fail, so the only error a handler may return is the poison
// marker (a payload that can never be applied; the run loop dead-letters it).
func fuzzedHandlers(t *testing.T) []fuzzedHandler {
	w := newWorld()
	w.seed(t)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	fix := func(c *kafkaconsumer.Consumer) fuzzedHandler {
		c.Logger, c.DLQ, c.DeadLetterInvalid = quiet, &fakeDLQWriter{}, true
		return fuzzedHandler{name: c.Name, handle: c.HandleMessage}
	}
	analytics := &kafkaconsumer.AnalyticsConsumer{
		Projection: &fakeProjection{}, DLQ: &fakeDLQWriter{}, DLQTopic: "fuzz.dlq", Logger: quiet,
	}
	return []fuzzedHandler{
		fix(w.inventoryConsumer()), fix(w.slottingConsumer()), fix(w.layoutConsumer()),
		fix(w.productMasterConsumer()), fix(w.demandConsumer()),
		{name: "analytics", handle: func(ctx context.Context, v []byte) error {
			return analytics.HandleMessage(ctx, kafkago.Message{Value: v})
		}},
	}
}

// okOutcome: nil, or the poison marker of a DeadLetterInvalid consumer. Anything else
// would be retried (and finally dead-lettered) as a transient failure, which a
// deterministic bad payload must never be.
func okOutcome(err error) bool {
	return err == nil || strings.HasPrefix(err.Error(), "poison message")
}

// FuzzConsumersHandleEventData: a well-formed CloudEvent envelope around ANY data
// payload never panics a consumer and is either applied/skipped (nil) or classified
// poison; it is never an error that would be retried.
func FuzzConsumersHandleEventData(f *testing.F) {
	f.Add(uint8(0), "ev-1", "F-01:SKU-1", []byte(`{"site_code":"S1","bin":"F-01","sku":"SKU-1","on_hand":3,"reserved":0,"version":2}`))
	f.Add(uint8(0), "ev-2", "b", []byte(`{"site_code":"S1","bin":"F-01","sku":"SKU-1","on_hand":-1,"version":0}`))
	f.Add(uint8(1), "ev-3", "r", []byte(`{"relocation_id":"rel-1","site_code":"S1","sku":"SKU-1","from_bin":"R-01","to_bin":"F-01","quantity":5,"reason":"REPLENISHMENT","source_ref":"repl-1"}`))
	f.Add(uint8(2), "ev-4", "p", []byte(`{"plan_id":"p2","site_id":"S1","approved_at":"2026-10-17T09:00:00Z","assignments":[{"sku":"SKU-1","slot":"F-01"}]}`))
	f.Add(uint8(3), "ev-5", "z", []byte(`{"zoneId":"z","siteCode":"S1","zoneCode":"FWD"}`))
	f.Add(uint8(6), "ev-6", "s", []byte(`{"sku":"SKU-1","level":"CASE","gtin":"123","units_per_pack":6,"version":1}`))
	f.Add(uint8(8), "ev-7", "d", []byte(`{"source_order_id":"o","line_no":1,"site_id":"S1","sku":"SKU-1","demanded_units":4,"state":"OPEN"}`))
	f.Add(uint8(9), "ev-8", "repl-1", []byte(`{"request_id":"repl-1","site_id":"S1","sku":"SKU-1","quantity":4,"priority":"NORMAL"}`))
	f.Add(uint8(12), "ev-9", "S1/SKU-1", []byte(`{"site_id":"S1","sku":"SKU-1","min_qty":1,"max_qty":9,"multiple":1,"version":1}`))
	f.Add(uint8(4), "", "", []byte(`null`))
	f.Add(uint8(5), "ev-0", "x", []byte(`[]`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, id, subject string, data []byte) {
		typ := fuzzedEventTypes[int(typeIdx)%len(fuzzedEventTypes)]
		raw := fuzzCloudEvent(id, typ, subject, data)
		if raw == nil {
			t.Skip()
		}
		for _, h := range fuzzedHandlers(t) {
			if err := h.handle(context.Background(), raw); !okOutcome(err) {
				t.Fatalf("%s consumer returned %v (type %s, data %q): want nil or poison", h.name, err, typ, data)
			}
		}
	})
}

// FuzzConsumersHandleRawMessage: any bytes at all on a topic never panic a consumer and
// never make it return a retryable error (a non-CloudEvent is logged and skipped).
func FuzzConsumersHandleRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"event_type":"flat"}`))
	f.Add([]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"` + kafkaconsumer.TypeSlotPlanApproved + `"}`))
	f.Add([]byte(`{"specversion":"0.3","id":"1","source":"/s","type":"x"}`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, h := range fuzzedHandlers(t) {
			if err := h.handle(context.Background(), raw); !okOutcome(err) {
				t.Fatalf("%s consumer returned %v for raw %q", h.name, err, raw)
			}
		}
	})
}
