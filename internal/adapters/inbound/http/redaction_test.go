package http

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type redactDBError struct{}

func (redactDBError) Error() string    { return "duplicate key value (sku)=(secret)" }
func (redactDBError) SQLState() string { return "23505" }

// redactLogs routes the default logger to a buffer for the rest of the test.
func redactLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func redactCheck(t *testing.T, sink string, buf *bytes.Buffer) {
	t.Helper()
	if got := buf.String(); strings.Contains(got, "secret") || !strings.Contains(got, "23505") {
		t.Errorf("%s logged %q", sink, got)
	}
}

func TestHTTPSinksDropDatabaseValues(t *testing.T) {
	err := fmt.Errorf("save: %w", redactDBError{})
	r := httptest.NewRequest(http.MethodPost, "/resources", nil)

	buf := redactLogs(t)
	writeError(httptest.NewRecorder(), r, err)
	redactCheck(t, "HTTP 500", buf)

	buf.Reset()
	writeReportStoreError(httptest.NewRecorder(), r, err)
	redactCheck(t, "report 500", buf)

	buf.Reset()
	NewReadiness(time.Second, time.Second, Dependency{Name: "postgres", Check: func(context.Context) error { return err }}).Failing(context.Background())
	redactCheck(t, "readiness", buf)

	buf.Reset()
	h := recoverPanic(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(redactDBError{}) }))
	h.ServeHTTP(httptest.NewRecorder(), r)
	redactCheck(t, "panic recovery", buf)
}
