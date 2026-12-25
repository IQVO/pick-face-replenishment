package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	ce "github.com/cloudevents/sdk-go/v2/event"
	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/pick-face-replenishment/internal/analytics/report"
)

// skipWarnEvery bounds the WARN lines for skipped (non-CloudEvents) messages:
// the first skip is logged, then at most one line per interval carrying the
// number suppressed since.
const skipWarnEvery = time.Minute

// The `<entity>` segments of the types this service publishes
// (com.warehouse.wms.pick-face-replenishment.<entity>.<EventName>). They
// mirror outbound/events without importing an outbound package (inbound
// adapters never depend on outbound ones, arch test).
const (
	analyticsEntityReplenishment = "replenishment"
	analyticsEntityPolicy        = "policy"
)

// analyticsKinds maps the FULL CloudEvents type of the four published events
// to their report.Kind. Every other type on the topic is acknowledged and
// ignored.
var analyticsKinds = map[string]report.Kind{
	cloudevents.Type(analyticsEntityReplenishment, string(report.KindReplenishmentRequested)): report.KindReplenishmentRequested,
	cloudevents.Type(analyticsEntityReplenishment, string(report.KindReplenishmentCompleted)): report.KindReplenishmentCompleted,
	cloudevents.Type(analyticsEntityReplenishment, string(report.KindReplenishmentCancelled)): report.KindReplenishmentCancelled,
	cloudevents.Type(analyticsEntityPolicy, string(report.KindReplenishmentPolicyDeclared)):   report.KindReplenishmentPolicyDeclared,
}

// analyticsData is the union of the analytics payload fields the projection
// reads (hand-mirrored from apis/asyncapi.yaml, never imported from the
// domain). The three request payloads carry request_id, site_id and sku;
// Requested and Completed a quantity; Requested a priority; Cancelled a reason;
// the policy declaration site_id, sku, the bounds and the version.
type analyticsData struct {
	RequestID string `json:"request_id"`
	SiteID    string `json:"site_id"`
	SKU       string `json:"sku"`
	Quantity  int64  `json:"quantity"`
	Priority  string `json:"priority"`
	Reason    string `json:"reason"`
	MinQty    int64  `json:"min_qty"`
	MaxQty    int64  `json:"max_qty"`
	Multiple  int64  `json:"multiple"`
	Version   int64  `json:"version"`
}

// AnalyticsConsumer is the projector's consumer (ADR 0008): it reads the
// analytics topic under a FIXED, env-supplied consumer group (at-least-once,
// offsets committed only after success) and folds each event into the
// analytical model through report.Projection.
//
// Outcomes per message (ADR 0008 section 5, the reference policy):
//   - not a CloudEvents 1.0 message: skipped and committed past, with a
//     rate-limited WARN;
//   - a valid CloudEvent of any other type: ignored, committed past;
//   - a known type with an unusable payload, or one the store
//     deterministically rejects (report.ErrRejected): dead-lettered AT ONCE to
//     "<topic>.dlq", then committed past;
//   - a transient failure (database down, timeout): the SAME message is
//     retried with capped exponential backoff and the offset is NOT committed;
//     it is never dead-lettered.
type AnalyticsConsumer struct {
	// Reader, when set, is used as-is (unit tests inject a fake); nil means
	// Run builds the real reader, after the topic wait (ADR 0017).
	Reader     Reader
	Projection report.Projection
	// DLQ publishes poison messages; DLQTopic is the projector's
	// "<topic>.dlq".
	DLQ      DeadLetterWriter
	DLQTopic string
	Logger   *slog.Logger
	Retry    RetryPolicy

	// Now is the clock of the skip-warning sampler (time.Now when nil).
	Now func() time.Time

	reader lazyReader // builds the real reader after the wait
	wait   topicWait  // ADR 0017: no group join before the topic exists

	skipsOnce sync.Once
	skips     *skipSampler
	sleep     sleepFunc // test hook; nil => real, ctx-cancellable sleep
}

// NewAnalyticsConsumer constructs the consumer for topic under groupID (an
// env-configured value from the composition root, never a literal). Its
// dead-letter writer targets topic + DLQSuffix. Nothing dials Kafka and no
// group joins here: Run builds the reader once the topic exists (ADR 0017).
func NewAnalyticsConsumer(brokers []string, topic, groupID string, projection report.Projection, logger *slog.Logger) *AnalyticsConsumer {
	cfg := readerConfig(brokers, topic, groupID)
	cfg.ErrorLogger = readerErrorLogger(defaultLogger(logger), "analytics consumer", topic)
	return &AnalyticsConsumer{
		reader:     lazyReader{cfg: cfg},
		wait:       newTopicWait(brokers, []string{topic}, logger),
		Projection: projection,
		DLQ:        newDLQWriter(brokers),
		DLQTopic:   topic + DLQSuffix,
		Logger:     defaultLogger(logger),
	}
}

// Run consumes until ctx is cancelled or the reader fails. It first waits for
// the topic to exist (ADR 0017), then builds the reader and joins.
func (c *AnalyticsConsumer) Run(ctx context.Context) error {
	if err := c.wait.await(ctx); err != nil {
		return err
	}
	loop := consumeLoop{
		reader: c.reader.open(c.Reader),
		handle: c.HandleMessage,
		logger: defaultLogger(c.Logger),
		name:   "analytics consumer",
		retry:  c.Retry,
		sleep:  c.sleep,
	}
	// No maxAttempts/deadLetter on the loop: a transient failure retries
	// forever (ADR 0008); the deterministic dead-letter happens inside
	// HandleMessage, immediately.
	return loop.run(ctx)
}

// Close releases the reader (the injected one, or the one Run built) and the
// dead-letter writer.
func (c *AnalyticsConsumer) Close() error {
	err := c.reader.close(c.Reader)
	if c.DLQ != nil {
		err = errors.Join(err, c.DLQ.Close())
	}
	return err
}

// HandleMessage processes one message; see the type comment for outcomes. A
// non-nil error is always transient (the loop retries the same message).
func (c *AnalyticsConsumer) HandleMessage(ctx context.Context, msg kafkago.Message) error {
	evt, err := cloudevents.Decode(msg.Value)
	if err != nil {
		c.skipped(ctx, msg, err)
		return nil
	}
	kind, known := analyticsKinds[evt.Type()]
	if !known {
		defaultLogger(c.Logger).DebugContext(ctx, "analytics: ignoring event of another type", "type", logSafe(evt.Type()), "event_id", logSafe(evt.ID()))
		return nil
	}
	pe, err := toReportEvent(kind, evt)
	if err != nil {
		//dlq:deterministic toReportEvent is a pure decode/validate of the message bytes (no ctx): the same message can never pass
		return c.deadLetter(ctx, msg, err)
	}
	if _, err := c.Projection.Apply(ctx, pe); err != nil {
		if errors.Is(err, report.ErrRejected) {
			//dlq:deterministic ErrRejected is minted only by the pure event validation or a Postgres SQLSTATE 22/23 rejection (analyticsstore.classify) -- never by a cancelled context
			return c.deadLetter(ctx, msg, err)
		}
		return fmt.Errorf("analytics: project %s %s: %w", kind, evt.ID(), err)
	}
	return nil
}

// toReportEvent validates a decoded CloudEvent of a known kind and maps it to
// a report.Event. Every error is deterministic (the same bytes can never
// pass).
func toReportEvent(kind report.Kind, evt ce.Event) (report.Event, error) {
	var d analyticsData
	if err := evt.DataAs(&d); err != nil {
		return report.Event{}, fmt.Errorf("decode %s data: %w", kind, decodeFailure[analyticsData](evt))
	}
	e := report.Event{Kind: kind, EventID: evt.ID(), At: evt.Time().UTC(), SiteID: d.SiteID, SKU: d.SKU}
	switch kind {
	case report.KindReplenishmentRequested:
		e.RequestID, e.Quantity, e.Priority = d.RequestID, d.Quantity, d.Priority
	case report.KindReplenishmentCompleted:
		e.RequestID, e.Quantity = d.RequestID, d.Quantity
	case report.KindReplenishmentCancelled:
		e.RequestID, e.CancelReason = d.RequestID, d.Reason
	case report.KindReplenishmentPolicyDeclared:
		e.Version, e.MinQty, e.MaxQty, e.Multiple = d.Version, d.MinQty, d.MaxQty, d.Multiple
	}
	if want := subjectOf(e); want != evt.Subject() {
		return report.Event{}, fmt.Errorf("%s %s: payload identifies %q but the subject is %q", kind, evt.ID(), want, evt.Subject())
	}
	if err := e.Validate(); err != nil {
		return report.Event{}, err
	}
	return e, nil
}

// subjectOf is the CloudEvents subject an event must carry: the request id for
// the request events, `<site_id>/<sku>` for the policy declaration.
func subjectOf(e report.Event) string {
	if e.Kind.IsRequest() {
		return e.RequestID
	}
	return e.SiteID + "/" + e.SKU
}

func (c *AnalyticsConsumer) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// skipped logs a skipped non-CloudEvents message, sampled.
func (c *AnalyticsConsumer) skipped(ctx context.Context, msg kafkago.Message, cause error) {
	failSpan(ctx, cause)
	c.skipsOnce.Do(func() { c.skips = &skipSampler{every: skipWarnEvery, now: c.now} })
	if emit, suppressed := c.skips.allow(); emit {
		defaultLogger(c.Logger).WarnContext(ctx, "analytics: skipping message that is not a CloudEvents 1.0 event (further skips are counted, not logged, until the next interval)",
			"error", sanitizeErr(cause), "topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset, "suppressed_since_last_warning", suppressed)
	}
}

// deadLetter publishes the raw, unmodified message to the DLQ with error
// context in headers, then lets the loop commit past it. A DLQ write failure
// is returned (transient: the loop retries the message) so a poison message is
// never lost.
func (c *AnalyticsConsumer) deadLetter(ctx context.Context, msg kafkago.Message, cause error) error {
	failSpan(ctx, cause)
	defaultLogger(c.Logger).ErrorContext(ctx, "analytics: dead-lettering a message that can never be projected",
		"error", sanitizeErr(cause), "dlq_topic", c.DLQTopic, "partition", msg.Partition, "offset", msg.Offset)
	if err := publishDeadLetter(ctx, c.DLQ, c.DLQTopic, msg, cause); err != nil {
		return fmt.Errorf("analytics: publish to dead-letter topic %s: %w", c.DLQTopic, err)
	}
	return nil
}

// skipSampler lets the first call through, then at most one per interval,
// reporting how many were suppressed in between.
type skipSampler struct {
	mu         sync.Mutex
	every      time.Duration
	now        func() time.Time
	last       time.Time
	suppressed int64
}

func (s *skipSampler) allow() (emit bool, suppressed int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.last.IsZero() || now.Sub(s.last) >= s.every {
		suppressed, s.suppressed, s.last = s.suppressed, 0, now
		return true, suppressed
	}
	s.suppressed++
	return false, 0
}
