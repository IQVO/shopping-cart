package cart_test

import (
	"regexp"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
	"github.com/IQVO/shopping-cart/internal/domain/shared"
)

var propPrefixPattern = regexp.MustCompile(`^[0-9A-Za-z]{1,10}\z`)

// TestPropValidPrefixMatchesItsGrammar: a destination prefix is 1 to MaxPrefixLen ASCII letters or digits.
func TestPropValidPrefixMatchesItsGrammar(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.OneOf(rapid.String(), rapid.StringMatching(`[0-9A-Za-z]{0,12}`), rapid.StringMatching(`[0-9A-Za-z]{0,4}[ -_@\[\]{}`+"`"+`/:]`)).Draw(t, "s")
		if got, want := cart.ValidPrefix(s), propPrefixPattern.MatchString(s); got != want {
			t.Fatalf("ValidPrefix(%q) = %v, want %v", s, got, want)
		}
	})
}

// TestPropCreateAcceptsOnlyValidIdentity: Create opens an empty OPEN cart at version 1 exactly when the
// ids are valid (the shopper is optional) and the instant is set; the creation instant is UTC micro-truncated.
func TestPropCreateAcceptsOnlyValidIdentity(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		id := rapid.OneOf(rapid.String(), rapid.StringMatching(`[A-Za-z0-9][A-Za-z0-9._:-]{0,64}`)).Draw(t, "id")
		shopper := rapid.OneOf(rapid.Just(""), rapid.String(), rapid.StringMatching(`[A-Za-z0-9][A-Za-z0-9._:-]{0,10}`)).Draw(t, "shopper")
		now := rapid.SampledFrom([]time.Time{{}, propT0, propT0.Add(123456789 * time.Nanosecond)}).Draw(t, "now")
		c, err := cart.Create(cart.ID(id), shopper, now)
		valid := shared.ValidID(id) && (shopper == "" || shared.ValidID(shopper)) && !now.IsZero()
		if valid != (err == nil) {
			t.Fatalf("Create(%q, %q, %v): err = %v, want valid = %v", id, shopper, now, err, valid)
		}
		if err != nil {
			if c != nil {
				t.Fatal("a rejected Create must not return a cart")
			}
			return
		}
		if c.State() != cart.StateOpen || c.Version() != 1 || len(c.Lines()) != 0 || c.ShopperID() != shopper ||
			!c.CreatedAt().Equal(shared.UTC(now)) || !c.LastChangedAt().Equal(c.CreatedAt()) {
			t.Fatalf("a fresh cart is wrong: %+v", c.Snapshot())
		}
	})
}

// TestPropAddingAnItemTwiceSumsAndBoundsTheQuantity: adding the same item twice merges into one line
// (decision H2) whose quantity is the sum, and a sum past MaxQuantity is rejected leaving the line as it was.
func TestPropAddingAnItemTwiceSumsAndBoundsTheQuantity(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		c, err := cart.Create("cart-1", "", propT0)
		if err != nil {
			t.Fatal(err)
		}
		a := rapid.IntRange(1, cart.MaxQuantity).Draw(t, "a")
		b := rapid.IntRange(1, cart.MaxQuantity).Draw(t, "b")
		if err := c.AddLine("item-a", a, true, propT0); err != nil {
			t.Fatal(err)
		}
		err = c.AddLine("item-a", b, true, propT0)
		lines := c.Lines()
		if a+b > cart.MaxQuantity {
			if err == nil || len(lines) != 1 || lines[0].Quantity != a {
				t.Fatalf("%d+%d exceeds the bound: err = %v, lines = %v", a, b, err, lines)
			}
			return
		}
		if err != nil || len(lines) != 1 || lines[0].Quantity != a+b {
			t.Fatalf("%d+%d: err = %v, lines = %v, want one line of %d", a, b, err, lines, a+b)
		}
	})
}
