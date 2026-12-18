package shared_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/shared"
)

var propIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}\z`)

// propAnyString mixes unconstrained strings with strings from the id alphabet, so both the accepting
// and the rejecting side of the validators are exercised.
func propAnyString() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.String(),
		rapid.StringMatching(`[A-Za-z0-9._:-]{0,70}`),
		rapid.StringMatching(` ?[a-z]{0,5}[\x00-\x1f\x7f]? ?`),
	)
}

// TestPropValidIDMatchesItsDocumentedGrammar: ValidID accepts exactly 1..64 characters of A-Za-z0-9._:-
// starting with a letter or a digit.
func TestPropValidIDMatchesItsDocumentedGrammar(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := propAnyString().Draw(t, "s")
		if got, want := shared.ValidID(s), propIDPattern.MatchString(s); got != want {
			t.Fatalf("ValidID(%q) = %v, want %v", s, got, want)
		}
	})
}

// TestPropValidTextMatchesItsDocumentedRule: ValidTextN accepts exactly the non-empty, trimmed strings of at
// most `limit` characters without control characters.
func TestPropValidTextMatchesItsDocumentedRule(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := propAnyString().Draw(t, "s")
		limit := rapid.IntRange(1, 80).Draw(t, "limit")
		want := s != "" && s == strings.TrimSpace(s) && utf8.RuneCountInString(s) <= limit &&
			!strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
		if got := shared.ValidTextN(s, limit); got != want {
			t.Fatalf("ValidTextN(%q, %d) = %v, want %v", s, limit, got, want)
		}
		if shared.ValidText(s) != shared.ValidTextN(s, shared.MaxText) {
			t.Fatalf("ValidText(%q) disagrees with ValidTextN at MaxText", s)
		}
	})
}

// TestPropUTCNormalizesAnInstant: UTC is idempotent, lands in UTC on a whole microsecond, never moves the
// instant by a microsecond or more (and never forward), and keeps the zero time zero.
func TestPropUTCNormalizesAnInstant(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		loc := time.FixedZone("z", rapid.IntRange(-12*3600, 14*3600).Draw(t, "offset"))
		in := time.Unix(rapid.Int64Range(-1<<33, 1<<34).Draw(t, "sec"), rapid.Int64Range(0, 999_999_999).Draw(t, "nsec")).In(loc)
		out := shared.UTC(in)
		if out.Location() != time.UTC || out.Nanosecond()%1000 != 0 {
			t.Fatalf("UTC(%v) = %v: want UTC on a whole microsecond", in, out)
		}
		if d := in.Sub(out); d < 0 || d >= time.Microsecond {
			t.Fatalf("UTC(%v) = %v moved the instant by %v", in, out, d)
		}
		if again := shared.UTC(out); !again.Equal(out) || again != out {
			t.Fatalf("UTC is not idempotent: %v then %v", out, again)
		}
	})
	if !shared.UTC(time.Time{}).IsZero() {
		t.Fatal("UTC(zero) must stay zero")
	}
}

// TestPropInvalidAndCorruptNeverCrossSentinels: a formatted cause keeps its own sentinel and never the other.
func TestPropInvalidAndCorruptNeverCrossSentinels(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cause := rapid.String().Draw(t, "cause")
		inv, cor := shared.Invalid("%s", cause), shared.Corrupt("%s", cause)
		if !strings.Contains(inv.Error(), cause) || !strings.Contains(cor.Error(), cause) {
			t.Fatalf("the cause %q is lost: %v / %v", cause, inv, cor)
		}
		if !errors.Is(inv, shared.ErrValidation) || errors.Is(inv, shared.ErrInvalidSnapshot) ||
			!errors.Is(cor, shared.ErrInvalidSnapshot) || errors.Is(cor, shared.ErrValidation) {
			t.Fatalf("sentinels crossed: %v / %v", inv, cor)
		}
	})
}
