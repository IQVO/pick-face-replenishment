package http

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

// TestIfMatchRoundTripsTheEtagProp: the etag of any version parses back to it, quoted or
// not; present-but-garbage is an error; absent is "not present".
func TestIfMatchRoundTripsTheEtagProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		v := rapid.Int64Min(0).Draw(t, "version")
		tag := etag(v)
		for _, raw := range []string{tag, strings.Trim(tag, `"`)} {
			r := httptest.NewRequest(http.MethodPut, "/", http.NoBody)
			r.Header.Set("If-Match", raw)
			got, present, err := parseIfMatch(r)
			if err != nil || !present || got != v {
				t.Fatalf("parseIfMatch(%q) = %d, %v, %v; want %d", raw, got, present, err, v)
			}
		}
	})
	r := httptest.NewRequest(http.MethodPut, "/", http.NoBody)
	if v, present, err := parseIfMatch(r); v != 0 || present || err != nil {
		t.Fatalf("absent If-Match = %d, %v, %v", v, present, err)
	}
}

// FuzzParseIfMatch: any header value is either rejected, or is optional quotes around
// digits that fit an int64 and equal the version returned.
func FuzzParseIfMatch(f *testing.F) {
	for _, s := range []string{`"3"`, `3`, ``, `""`, `"`, `W/"3"`, `-1`, `+1`, `99999999999999999999`, `"3`, `3"`, `0x10`, ` 3`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		r := httptest.NewRequest(http.MethodPut, "/", http.NoBody)
		r.Header["If-Match"] = []string{raw}
		v, present, err := parseIfMatch(r)
		if raw == "" {
			if present || err != nil {
				t.Fatalf("empty header = present %v err %v", present, err)
			}
			return
		}
		if !present {
			t.Fatalf("header %q not reported present", raw)
		}
		if err != nil {
			return
		}
		digits := strings.TrimSuffix(strings.TrimPrefix(raw, `"`), `"`)
		if want, perr := strconv.ParseInt(digits, 10, 64); perr != nil || want != v || v < 0 {
			t.Fatalf("parseIfMatch(%q) = %d but digits %q parse to %d, %v", raw, v, digits, want, perr)
		}
	})
}

// TestPagingParamsProp: a query is accepted iff it uses only known parameters, limit is
// absent or one positive integer and cursor is given at most once; the accepted limit and
// cursor are exactly what was sent.
func TestPagingParamsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		q := url.Values{}
		wantOK, wantLimit, wantCursor := true, 0, ""
		switch rapid.IntRange(0, 4).Draw(t, "limit") {
		case 1:
			n := rapid.IntRange(-3, 600).Draw(t, "n")
			q.Set("limit", strconv.Itoa(n))
			wantLimit, wantOK = n, n >= 1
		case 2:
			q.Set("limit", rapid.SampledFrom([]string{"", "x", "1.5", " 2", "+3"}).Draw(t, "bad"))
			wantOK = q.Get("limit") == "+3"
			if wantOK {
				wantLimit = 3
			}
		case 3:
			q.Add("limit", "1")
			q.Add("limit", "2")
			wantOK = false
		}
		switch rapid.IntRange(0, 2).Draw(t, "cursor") {
		case 1:
			wantCursor = rapid.String().Draw(t, "c")
			q.Set("cursor", wantCursor)
		case 2:
			q.Add("cursor", "a")
			q.Add("cursor", "b")
			wantOK = false
		}
		if rapid.Bool().Draw(t, "unknown") {
			q.Set("wat", "1")
			wantOK = false
		}
		r := httptest.NewRequest(http.MethodGet, "/?"+q.Encode(), http.NoBody)
		limit, cursor, err := pagingParams(r)
		if (err == nil) != wantOK {
			t.Fatalf("pagingParams(%q): err=%v, want ok=%v", q.Encode(), err, wantOK)
		}
		if err == nil && (limit != wantLimit || cursor != wantCursor) {
			t.Fatalf("pagingParams(%q) = %d, %q; want %d, %q", q.Encode(), limit, cursor, wantLimit, wantCursor)
		}
		if err != nil && strings.Contains(err.Error(), "cursor must be given once") && !strings.Contains(err.Error(), usecases.ErrInvalidCursor.Error()) {
			t.Fatalf("repeated cursor must wrap ErrInvalidCursor: %v", err)
		}
	})
}
