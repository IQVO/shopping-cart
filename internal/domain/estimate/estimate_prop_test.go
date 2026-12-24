package estimate_test

import (
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
	"github.com/IQVO/shopping-cart/internal/domain/estimate"
)

var propTiers = []cart.Tier{cart.TierSameDay, cart.TierNextDay, cart.TierTwoDay, cart.TierStandard, cart.TierConsolidated}

func propItem(i int) string { return string(rune('a'+i)) + "-item" }

func propInput(t *rapid.T) estimate.Input {
	n := rapid.IntRange(0, 5).Draw(t, "lines")
	in := estimate.Input{
		Currency: "USD", Prices: map[string]int64{},
		Destination: rapid.OneOf(rapid.Just(""), rapid.StringMatching(`[0-9A-Za-z]{1,6}`)).Draw(t, "destination"),
	}
	for i := range n {
		in.Lines = append(in.Lines, cart.Line{CatalogItemID: propItem(i), Quantity: rapid.IntRange(1, cart.MaxQuantity).Draw(t, "qty")})
		if rapid.IntRange(0, 5).Draw(t, "priced") != 0 {
			in.Prices[propItem(i)] = rapid.Int64Range(0, 1_000_000).Draw(t, "price")
		}
	}
	for g := range rapid.IntRange(0, 3).Draw(t, "groups") {
		grp := estimate.Group{GroupNo: g + 1, Tier: rapid.SampledFrom(propTiers).Draw(t, "tier"), Selected: rapid.Bool().Draw(t, "selected")}
		grp.LineNos = rapid.SliceOfNDistinct(rapid.IntRange(0, n+1), 0, 4, func(i int) int { return i }).Draw(t, "lineNos")
		in.Groups = append(in.Groups, grp)
	}
	// thresholds include the exact goods of a group, so the "at or over" boundary is exercised
	thresholds := []int64{0, 0, 1000, 50_000, 5_000_000}
	for _, g := range in.Groups {
		if goods, _ := propGoods(in, g.LineNos); goods > 0 {
			thresholds = append(thresholds, goods)
		}
	}
	if rapid.IntRange(0, 4).Draw(t, "schedule") != 0 {
		in.Schedule = &estimate.Schedule{Version: 1, Tiers: map[cart.Tier]estimate.TierCharge{}}
		for _, tier := range propTiers {
			if rapid.IntRange(0, 4).Draw(t, "hasTier") != 0 {
				in.Schedule.Tiers[tier] = estimate.TierCharge{
					ChargeMinor:   rapid.Int64Range(0, 100_000).Draw(t, "charge"),
					FreeOverMinor: rapid.SampledFrom(thresholds).Draw(t, "freeOver"),
				}
			}
		}
	}
	if rapid.IntRange(0, 4).Draw(t, "taxTable") != 0 {
		in.TaxTable = &estimate.TaxTable{Version: 1}
		for range rapid.IntRange(0, 3).Draw(t, "bands") {
			from := rapid.StringMatching(`[0-9A-Z]{3}`).Draw(t, "from")
			to := rapid.StringMatching(`[0-9A-Z]{3}`).Draw(t, "to")
			in.TaxTable.Bands = append(in.TaxTable.Bands, estimate.TaxBand{From: from, To: to, RateBasisPoints: rapid.IntRange(0, 3000).Draw(t, "rate")})
		}
	}
	return in
}

// propGoods is the independent reading of "price times quantity" over a set of 1-based line numbers.
func propGoods(in estimate.Input, lineNos []int) (sum int64, allPriced bool) {
	allPriced = true
	for _, n := range lineNos {
		if n < 1 || n > len(in.Lines) {
			continue
		}
		p, ok := in.Prices[in.Lines[n-1].CatalogItemID]
		if !ok {
			allPriced = false
			continue
		}
		sum += p * int64(in.Lines[n-1].Quantity)
	}
	return sum, allPriced
}

func propDelivery(in estimate.Input) (charge int64, known bool) {
	if len(in.Groups) == 0 || in.Schedule == nil {
		return 0, false
	}
	known = true
	for _, g := range in.Groups {
		tc, ok := in.Schedule.Tiers[g.Tier]
		if !g.Selected || !ok {
			known = false
			continue
		}
		goods, _ := propGoods(in, g.LineNos)
		if tc.FreeOverMinor > 0 && goods >= tc.FreeOverMinor {
			continue
		}
		charge += tc.ChargeMinor
	}
	return charge, known
}

func propBand(in estimate.Input) (rate int, banded bool) {
	if in.TaxTable == nil || len(in.Destination) < 3 {
		return 0, false
	}
	p := strings.ToUpper(in.Destination[:3])
	for _, b := range in.TaxTable.Bands {
		if p >= b.From && p <= b.To {
			return b.RateBasisPoints, true
		}
	}
	return 0, false
}

// propAllLines is the 1-based numbers of every line of the input.
func propAllLines(in estimate.Input) []int {
	all := make([]int, len(in.Lines))
	for i := range all {
		all[i] = i + 1
	}
	return all
}

// propCheckTax: tax is base*rate/10000 rounded half up, i.e. tax*10000 <= base*rate + 5000 < (tax+1)*10000.
func propCheckTax(t *rapid.T, got estimate.Estimate, base int64, rate int) {
	t.Helper()
	if num := base*int64(rate) + 5000; got.TaxMinor*10000 > num || num >= (got.TaxMinor+1)*10000 {
		t.Fatalf("tax = %d for base %d at %d bp", got.TaxMinor, base, rate)
	}
}

// propCheckRateFor: the rate lookup reads the first three characters, case-insensitively.
func propCheckRateFor(t *rapid.T, in estimate.Input, rate int) {
	t.Helper()
	if tr := in.TaxTable; tr != nil {
		if r := tr.RateFor(in.Destination); r != rate || tr.RateFor(strings.ToLower(in.Destination)) != r {
			t.Fatalf("RateFor(%q) = %d, want %d (case-insensitive)", in.Destination, r, rate)
		}
	}
}

// TestPropComputeMatchesTheDocumentedArithmetic: goods + delivery, tax rounded half up on that base,
// the total is their sum, the figures are never negative, a missing destination shows only the item
// subtotal, and Complete holds exactly when every price, selection, tier charge and tax band is known.
func TestPropComputeMatchesTheDocumentedArithmetic(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := propInput(t)
		got := estimate.Compute(in)
		items, priced := propGoods(in, propAllLines(in))
		if got.ItemsMinor != items || got.Currency != in.Currency {
			t.Fatalf("items = %d %s, want %d %s", got.ItemsMinor, got.Currency, items, in.Currency)
		}
		if in.Destination == "" {
			if got.DeliveryMinor != 0 || got.TaxMinor != 0 || got.TotalMinor != items || got.Complete {
				t.Fatalf("no destination: only the subtotal may show, got %+v", got)
			}
			return
		}
		delivery, deliveryKnown := propDelivery(in)
		rate, banded := propBand(in)
		if got.DeliveryMinor != delivery {
			t.Fatalf("delivery = %d, want %d", got.DeliveryMinor, delivery)
		}
		propCheckTax(t, got, items+delivery, rate)
		if got.TotalMinor != got.ItemsMinor+got.DeliveryMinor+got.TaxMinor || got.TaxMinor < 0 || got.DeliveryMinor < 0 {
			t.Fatalf("total %d != items %d + delivery %d + tax %d", got.TotalMinor, got.ItemsMinor, got.DeliveryMinor, got.TaxMinor)
		}
		if want := priced && deliveryKnown && banded; got.Complete != want {
			t.Fatalf("Complete = %v, want %v (priced %v, delivery known %v, banded %v)", got.Complete, want, priced, deliveryKnown, banded)
		}
		propCheckRateFor(t, in, rate)
	})
}

// TestPropMoreOfAPricedLineNeverLowersTheSubtotal: raising a quantity or a price never lowers ItemsMinor
// or the total of an estimate with no delivery or tax to move (metamorphic check on the goods sum).
func TestPropMoreOfAPricedLineNeverLowersTheSubtotal(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := propInput(t)
		in.Destination = ""
		if len(in.Lines) == 0 {
			return
		}
		before := estimate.Compute(in)
		i := rapid.IntRange(0, len(in.Lines)-1).Draw(t, "line")
		in.Lines = append([]cart.Line(nil), in.Lines...)
		in.Lines[i].Quantity += rapid.IntRange(0, 10).Draw(t, "more")
		after := estimate.Compute(in)
		if after.ItemsMinor < before.ItemsMinor || after.TotalMinor < before.TotalMinor {
			t.Fatalf("subtotal fell from %d to %d after raising a quantity", before.ItemsMinor, after.ItemsMinor)
		}
	})
}
