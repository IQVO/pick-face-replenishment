package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	ce "github.com/cloudevents/sdk-go/v2/event"
	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

// errBadPayload marks a CloudEvent whose `data` cannot be decoded: a
// deterministic problem, never retried.
var errBadPayload = errors.New("malformed event payload")

// errPoison marks a message a DeadLetterInvalid consumer can never apply
// (malformed payload, missing required field): the run loop dead-letters it at
// once, without retrying, and commits past it.
var errPoison = errors.New("poison message")

// HandlerFunc applies one decoded CloudEvent. nil means done (or deterministic
// and skippable); a non-nil error is transient unless it wraps errBadPayload or
// usecases.ErrInvalidEvent.
type HandlerFunc func(ctx context.Context, e ce.Event) error

// Consumer is one consumer: it reads Topic under a stable consumer group and
// dispatches each message on the FULL CloudEvents `type` to its handler. Types
// it has no handler for are ignored.
type Consumer struct {
	Name  string
	Topic string
	// Reader, when set, is used as-is (unit tests inject a fake); nil means
	// Run builds the real reader, after the topic wait (ADR 0017).
	Reader   Reader
	Handlers map[string]HandlerFunc
	Logger   *slog.Logger
	Retry    RetryPolicy

	// DLQ is the dead-letter writer (topic Topic + DLQSuffix): a transient
	// failure is retried maxHandlerAttempts times before the message is
	// published there instead of blocking the partition forever.
	DLQ DeadLetterWriter

	// DeadLetterInvalid, with a DLQ, dead-letters a CloudEvent of a handled
	// type whose payload can never be applied at once instead of skipping it.
	// Not-a-CloudEvent and unknown types are still skipped.
	DeadLetterInvalid bool

	reader lazyReader // builds the real reader after the wait
	wait   topicWait  // ADR 0017: no group join before the topic exists

	sleep sleepFunc // test hook; nil => real, ctx-cancellable sleep
}

// newConsumer builds a Consumer reading topic from brokers under groupID (from
// an environment variable at the composition root, never a literal).
// Nothing dials Kafka and no group joins here: Run builds the reader once the
// topic exists (ADR 0017). Every New*Consumer constructor goes through here.
func newConsumer(name string, brokers []string, topic, groupID string, handlers map[string]HandlerFunc, logger *slog.Logger) *Consumer {
	cfg := readerConfig(brokers, topic, groupID)
	// kafka-go retries a failing group join or an unreachable broker silently
	// unless it is given an ErrorLogger: surface every such failure as an
	// ERROR log line, so the retry is visible. A topic that does not exist yet
	// is NOT such a failure: the join succeeds with an empty assignment and
	// is never rebalanced, which is why Run waits for the topic first.
	cfg.ErrorLogger = readerErrorLogger(defaultLogger(logger), name, topic)
	return &Consumer{
		Name:              name,
		Topic:             topic,
		reader:            lazyReader{cfg: cfg},
		wait:              newTopicWait(brokers, []string{topic}, logger),
		Handlers:          handlers,
		Logger:            defaultLogger(logger),
		DLQ:               newDLQWriter(brokers),
		DeadLetterInvalid: true,
	}
}

// Run consumes until ctx is cancelled or the reader fails. A message's offset
// is committed only after HandleMessage returned nil; a transient failure
// retries the SAME message with capped exponential backoff, up to
// maxHandlerAttempts, then dead-letters it. It first waits for the topic to
// exist (ADR 0017), then builds the reader and joins.
func (c *Consumer) Run(ctx context.Context) error {
	if err := c.wait.await(ctx); err != nil {
		return err
	}
	loop := consumeLoop{
		reader: c.reader.open(c.Reader),
		handle: func(ctx context.Context, msg kafkago.Message) error { return c.HandleMessage(ctx, msg.Value) },
		logger: defaultLogger(c.Logger),
		name:   c.Name,
		retry:  c.Retry,
		sleep:  c.sleep,
	}
	if c.DLQ != nil {
		loop.maxAttempts = maxHandlerAttempts
		loop.deadLetter = func(ctx context.Context, msg kafkago.Message, cause error) error {
			return publishDeadLetter(ctx, c.DLQ, c.Topic+DLQSuffix, msg, cause)
		}
	}
	return loop.run(ctx)
}

// Close releases the reader (the injected one, or the one Run built; none
// before Run) and the dead-letter writer.
func (c *Consumer) Close() error {
	err := c.reader.close(c.Reader)
	if c.DLQ != nil {
		err = errors.Join(err, c.DLQ.Close())
	}
	return err
}

// HandleMessage decodes one CloudEvents 1.0 message and dispatches it. It
// returns nil for everything deterministic (logged at WARN: not a valid
// CloudEvent, a payload the use case refuses; silently: a type this consumer
// does not act on) and a non-nil error ONLY for a transient failure, after the
// unit of work rolled back, or errPoison for a payload a DeadLetterInvalid
// consumer dead-letters.
func (c *Consumer) HandleMessage(ctx context.Context, value []byte) error {
	logger := defaultLogger(c.Logger)
	e, err := cloudevents.Decode(value)
	if err != nil {
		failSpan(ctx, err)
		logger.WarnContext(ctx, "skipping a message that is not a valid CloudEvent", "consumer", c.Name, "topic", c.Topic, "error", sanitizeErr(err))
		return nil
	}
	handle, ok := c.Handlers[e.Type()]
	if !ok {
		return nil
	}
	err = handle(ctx, e)
	if !errors.Is(err, errBadPayload) && !errors.Is(err, usecases.ErrInvalidEvent) {
		return err
	}
	failSpan(ctx, err)
	if c.DeadLetterInvalid && c.DLQ != nil {
		logger.WarnContext(ctx, "dead-lettering an event that can never be applied", "consumer", c.Name, "type", logSafe(e.Type()), "event_id", logSafe(e.ID()), "error", sanitizeErr(err))
		return fmt.Errorf("%w: %w", errPoison, err)
	}
	logger.WarnContext(ctx, "skipping an event that can never be applied", "consumer", c.Name, "type", logSafe(e.Type()), "event_id", logSafe(e.ID()), "error", sanitizeErr(err))
	return nil
}

// decodeData decodes e's JSON `data` into a T.
func decodeData[T any](e ce.Event) (T, error) {
	var v T
	if err := e.DataAs(&v); err != nil {
		return v, decodeFailure[T](e)
	}
	return v, nil
}

// logOutcome records what a consumer use case did.
func logOutcome(ctx context.Context, logger *slog.Logger, e ce.Event, outcome usecases.Outcome) {
	logger.InfoContext(ctx, "event processed", "type", logSafe(e.Type()), "event_id", logSafe(e.ID()), "subject", logSafe(e.Subject()), "outcome", logSafe(string(outcome)))
}

// apply is the tail every handler shares: it runs the use case on the decoded
// payload and logs the outcome when it succeeded.
func apply(ctx context.Context, logger *slog.Logger, e ce.Event, run func() (usecases.Outcome, error)) error {
	outcome, err := run()
	if err != nil {
		return err
	}
	logOutcome(ctx, logger, e, outcome)
	return nil
}
