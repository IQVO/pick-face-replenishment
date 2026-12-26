package kafka

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	ce "github.com/cloudevents/sdk-go/v2/event"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/pick-face-replenishment/internal/analytics/report"
	"github.com/claudioed/pick-face-replenishment/internal/application/errdesc"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

// Event-derived values (CloudEvent ids, types, subjects, payload fields) are
// external input: strip CR and LF before they reach a log attribute so a
// crafted event cannot forge a log line. Decode, validation and Postgres error
// texts quote the payload, so logs and spans carry a fixed reason for those;
// the full cause stays in the dead letter's x-dlq-error header.

// sanitizeErr is the text of err that may reach a log or a span ("" for nil).
func sanitizeErr(err error) string {
	var sqlErr interface{ SQLState() string }
	switch {
	case err == nil:
		return ""
	case errors.As(err, &sqlErr):
		return "postgres error (SQLSTATE " + logSafe(sqlErr.SQLState()) + ")"
	case errors.Is(err, cloudevents.ErrNotCloudEvent):
		return "not a CloudEvents 1.0 event"
	case errors.Is(err, errBadPayload):
		return logSafe(err.Error()) // built by decodeFailure: names no value
	case errors.Is(err, usecases.ErrInvalidEvent), errors.Is(err, report.ErrInvalidEvent):
		return "the event fails validation"
	case errors.Is(err, report.ErrRejected):
		return "the analytical store rejected the event"
	default:
		return errdesc.Describe(err)
	}
}

// decodeFailure says why e's data does not decode into a T without quoting it:
// DataAs errors embed the whole payload.
func decodeFailure[T any](e ce.Event) error {
	var v T
	err := json.Unmarshal(e.Data(), &v)
	var typeErr *json.UnmarshalTypeError
	var syntaxErr *json.SyntaxError
	switch {
	case errors.As(err, &typeErr):
		return fmt.Errorf("%w: field %q is not a %s", errBadPayload, typeErr.Field, reflect.Type.Kind(typeErr.Type))
	case errors.As(err, &syntaxErr):
		return fmt.Errorf("%w: data is not valid JSON", errBadPayload)
	default:
		return fmt.Errorf("%w: data does not have the expected shape", errBadPayload)
	}
}
