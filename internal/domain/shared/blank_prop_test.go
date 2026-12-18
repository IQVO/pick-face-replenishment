package shared_test

import (
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/domain/shared"
)

// TestIsBlankIsAMonoidOverConcatenationProp: a string is blank iff every rune is
// white space, so IsBlank(a+b) == IsBlank(a) && IsBlank(b), the empty string is blank,
// and padding a non-blank string with ECMA-262 space never makes it blank.
func TestIsBlankIsAMonoidOverConcatenationProp(t *testing.T) {
	spaces := rapid.SampledFrom([]rune{' ', '\t', '\n', '\v', '\f', '\r', 0xFEFF, 0x2028, 0x2029, 0x00A0, 0x3000})
	text := rapid.OneOf(rapid.String(), rapid.StringOfN(spaces, 0, 6, -1))
	rapid.Check(t, func(t *rapid.T) {
		a, b := text.Draw(t, "a"), text.Draw(t, "b")
		if got, want := shared.IsBlank(a+b), shared.IsBlank(a) && shared.IsBlank(b); got != want {
			t.Fatalf("IsBlank(%q+%q) = %v, want %v", a, b, got, want)
		}
		pad := rapid.StringOfN(spaces, 0, 4, -1).Draw(t, "pad")
		if shared.IsBlank(pad+"x"+pad) || !shared.IsBlank(pad) || !shared.IsBlank("") {
			t.Fatalf("padding %q changed blankness", pad)
		}
		if !shared.IsBlank(strings.Repeat(" ", 3)) || shared.IsBlank("\u0085") {
			t.Fatalf("NEL must not be blank, spaces must")
		}
	})
}
