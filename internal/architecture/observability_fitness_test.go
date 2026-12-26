package architecture

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Observability standard v2 (ADR 0018): every binary logs through
// telemetry.WithTraceContext, and every pgxpool is opened by pgtrace.Open.
var (
	jsonHandler = regexp.MustCompile(`slog\.NewJSONHandler\(`)
	wrapped     = regexp.MustCompile(`telemetry\.WithTraceContext\(slog\.NewJSONHandler\(`)
	rawPool     = regexp.MustCompile(`pgxpool\.New(WithConfig)?\(`)
)

func unwrappedLogger(src string) bool {
	return len(jsonHandler.FindAllString(src, -1)) > len(wrapped.FindAllString(src, -1))
}

func TestLoggersCarryTraceContextAndPoolsAreTraced(t *testing.T) {
	for _, root := range []string{"../../cmd", "../../internal"} {
		if err := filepath.WalkDir(root, checkObservability(t)); err != nil {
			t.Fatal(err)
		}
	}
}

func checkObservability(t *testing.T) fs.WalkDirFunc {
	return func(path string, d fs.DirEntry, err error) error {
		slashed := filepath.ToSlash(path)
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			strings.Contains(slashed, "internal/testing/") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if unwrappedLogger(string(b)) {
			t.Errorf("%s: WHAT: slog JSON handler without trace ids. WHY: log lines cannot be joined to traces. FIX: wrap it in telemetry.WithTraceContext(...)", path)
		}
		if rawPool.Match(b) && !strings.Contains(slashed, "outbound/pgtrace/") {
			t.Errorf("%s: WHAT: pgxpool opened directly. WHY: its queries are untraced or leak error text. FIX: open it with pgtrace.Open", path)
		}
		return nil
	}
}

func TestObservabilityDetectorsFailOnBadFixtures(t *testing.T) {
	if !unwrappedLogger(`slog.New(slog.NewJSONHandler(os.Stdout, nil))`) {
		t.Error("an unwrapped handler passed")
	}
	if !rawPool.MatchString(`pgxpool.NewWithConfig(ctx, cfg)`) || !rawPool.MatchString(`pgxpool.New(ctx, url)`) {
		t.Error("an untraced pool passed")
	}
}
