package kafka

import (
	"context"
	"log/slog"
	"time"

	ce "github.com/cloudevents/sdk-go/v2/event"

	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

// DemandTopic is order-management's integration topic; this service acts only
// on SiteSkuDemandChanged there (ADR 0015). Every other type on the topic —
// OrderAllocated, OrderPartiallyAllocated, OrderRepromised, anything future —
// is silently ignored.
const DemandTopic = "warehouse.order-management.events"

// The order-management type this service acts on, byte-identical to its
// AsyncAPI (the PII-free demand projection of its ADR 0035, amended by its
// ADR 0044).
const TypeSiteSkuDemandChanged = "com.warehouse.wes.order-management.siteskudemand.SiteSkuDemandChanged"

// siteSkuDemandChangedData mirrors the pinned SiteSkuDemandChanged v1 payload
// (restated here, never imported). The Kafka key `<source_order_id>/line/
// <line_no>` is not read: the line-scoped key is what orders one line's facts
// on their partition, and the fetch-commit loop preserves that order.
type siteSkuDemandChangedData struct {
	SourceOrderID     string    `json:"source_order_id"`
	LineNo            int64     `json:"line_no"`
	SiteID            string    `json:"site_id"`
	SKU               string    `json:"sku"`
	DemandedUnits     int64     `json:"demanded_units"`
	DueAt             time.Time `json:"due_at"`
	State             string    `json:"state"`
	AssignmentVersion string    `json:"assignment_version"`
}

// DemandHandlers maps order-management's consumed type to its use case.
func DemandHandlers(demand *usecases.ApplyDemand, logger *slog.Logger) map[string]HandlerFunc {
	logger = defaultLogger(logger)
	return map[string]HandlerFunc{
		TypeSiteSkuDemandChanged: func(ctx context.Context, e ce.Event) error {
			d, err := decodeData[siteSkuDemandChangedData](e)
			if err != nil {
				return err
			}
			return apply(ctx, logger, e, func() (usecases.Outcome, error) {
				return demand.Handle(ctx, e.ID(), usecases.DemandFact{
					SiteCode: d.SiteID, SKU: d.SKU, SourceOrderID: d.SourceOrderID, LineNo: d.LineNo,
					DemandedUnits: d.DemandedUnits, State: d.State, DueAt: d.DueAt,
					AssignmentVersion: d.AssignmentVersion, AsOf: e.Time(),
				})
			})
		},
	}
}

// NewDemandConsumer reads order-management's topic under groupID
// (DEMAND_CONSUMER_GROUP, never a literal).
func NewDemandConsumer(brokers []string, groupID string, demand *usecases.ApplyDemand, logger *slog.Logger) *Consumer {
	return NewDemandConsumerForTopic(brokers, DemandTopic, groupID, demand, logger)
}

// NewDemandConsumerForTopic is NewDemandConsumer on an explicit topic.
func NewDemandConsumerForTopic(brokers []string, topic, groupID string, demand *usecases.ApplyDemand, logger *slog.Logger) *Consumer {
	return newConsumer("demand consumer", brokers, topic, groupID, DemandHandlers(demand, logger), logger)
}
