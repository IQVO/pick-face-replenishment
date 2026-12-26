package outbox

import (
	"fmt"
	"strings"
	"testing"
)

type redactDBError struct{}

func (redactDBError) Error() string    { return "duplicate key value (sku)=(secret)" }
func (redactDBError) SQLState() string { return "23505" }

// The relay's "pass failed" and "attempt cap" records both log sanitizeErr.
func TestRelayErrorTextDropsDatabaseValues(t *testing.T) {
	got := sanitizeErr(fmt.Errorf("claim: %w", redactDBError{}))
	if strings.Contains(got, "secret") || !strings.Contains(got, "23505") {
		t.Fatalf("got %q", got)
	}
}
