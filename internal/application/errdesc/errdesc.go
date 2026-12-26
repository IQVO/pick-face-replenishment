// Package errdesc describes an error for logs without the values its text
// would otherwise quote.
package errdesc

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var lineBreaks = strings.NewReplacer("\r", "", "\n", "")

// Describe returns err's text as one line. A Postgres error keeps its SQLSTATE
// only; JSON and time parsing failures keep their kind; request URLs lose their
// query and userinfo. It returns "" for a nil error.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	var (
		pg     interface{ SQLState() string }
		syntax *json.SyntaxError
		typed  *json.UnmarshalTypeError
		clock  *time.ParseError
	)
	switch {
	case errors.As(err, &pg):
		return "postgres error (SQLSTATE " + pg.SQLState() + ")"
	case errors.As(err, &syntax):
		return "invalid JSON"
	case errors.As(err, &typed):
		return lineBreaks.Replace("wrong JSON type for field " + typed.Field)
	case errors.As(err, &clock):
		return "invalid time value"
	default:
		return lineBreaks.Replace(scrub(err.Error(), err))
	}
}
