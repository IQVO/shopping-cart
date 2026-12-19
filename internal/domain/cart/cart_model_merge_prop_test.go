package cart_test

import (
	"fmt"
	"reflect"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// The MergeInto action of the cart model test: it runs against a second, freshly built target cart
// and checks both carts.

// mergeTarget builds a target cart holding n distinct lines (with overlap, the first five are the
// items the model cart uses, so quantities merge; without, a full target refuses any new line), optionally with a quote and a selection to be cleared.
func (h *propHarness) mergeTarget(t *rapid.T, shopper string, n int) *cart.Cart {
	target, err := cart.Create("target-1", shopper, h.now)
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	overlap := rapid.Bool().Draw(t, "overlap")
	for i := range n {
		item := fmt.Sprintf("tgt-%d", i)
		if overlap && i < 5 {
			item = fmt.Sprintf("item-%c", 'a'+i)
		}
		if err := target.AddLine(item, rapid.SampledFrom([]int{1, 60}).Draw(t, "targetQty"), true, h.now); err != nil {
			t.Fatalf("seed target: %v", err)
		}
	}
	if rapid.Bool().Draw(t, "targetQuoted") {
		q := cart.DeliveryQuote{QuotedAt: h.now, Groups: []cart.QuoteGroup{{GroupNo: 1, Offers: []cart.QuotedOffer{h.genOffer(t, 1, "t1")}}}}
		if err := target.SetDestination("787", h.now); err != nil {
			t.Fatalf("target destination: %v", err)
		}
		if err := target.QuoteDelivery(q, h.now); err != nil {
			t.Fatalf("target quote: %v", err)
		}
		if err := target.SelectDelivery(1, "t1", h.now); err != nil {
			t.Fatalf("target select: %v", err)
		}
	}
	if rapid.IntRange(0, 7).Draw(t, "closeTarget") == 0 {
		if err := target.CloseOnCheckoutCompleted("sess-t", h.now); err != nil {
			t.Fatalf("close target: %v", err)
		}
	}
	target.PullEvents()
	return target
}

// mergeExpect is the spec of MergeInto: from's quantities add up, capped at MaxQuantity, unknown items
// append, and a merge past MaxLines changes nothing.
func (h *propHarness) mergeExpect(target *cart.Cart, kind string) (merged []cart.Line, want error) {
	switch {
	case h.closedErr() != nil:
		return nil, cart.ErrCartClosed
	case kind != "other", target.ShopperID() == "", h.m.shopper != "" && h.m.shopper != target.ShopperID():
		return nil, cart.ErrMergeTarget
	case target.State() != cart.StateOpen:
		return nil, cart.ErrMergeTarget
	}
	merged = target.Lines()
	for _, l := range h.m.lines {
		found := false
		for i := range merged {
			if merged[i].CatalogItemID == l.CatalogItemID {
				merged[i].Quantity = min(merged[i].Quantity+l.Quantity, cart.MaxQuantity)
				found = true
			}
		}
		if found {
			continue
		}
		if len(merged) >= cart.MaxLines {
			return nil, cart.ErrTooManyLines
		}
		merged = append(merged, l)
	}
	return merged, nil
}

func (h *propHarness) merge(t *rapid.T) {
	h.tick()
	if !h.rare() {
		return
	}
	shopper := rapid.SampledFrom([]string{"shopper-1", "shopper-1", "", "shopper-2"}).Draw(t, "targetShopper")
	n := rapid.SampledFrom([]int{0, 3, 5, 70, 99, 100, 100, 100}).Draw(t, "targetLines")
	target := h.mergeTarget(t, shopper, n)
	// kind: another cart, the cart itself, or another object restored from the cart's own snapshot.
	kind := rapid.SampledFrom([]string{"other", "other", "other", "other", "other", "self", "sameID"}).Draw(t, "kind")
	switch kind {
	case "self":
		target = h.c
	case "sameID":
		twin, err := cart.Restore(h.c.Snapshot())
		if err != nil {
			t.Fatalf("restore twin: %v", err)
		}
		target = twin
	}
	merged, want := h.mergeExpect(target, kind)
	targetBefore := target.Snapshot()
	if !h.expect("merge", h.c.MergeInto(target, h.now), want) {
		if kind == "other" && !reflect.DeepEqual(target.Snapshot(), targetBefore) {
			t.Fatalf("a refused MergeInto (%v) changed the target", want)
		}
		return
	}
	h.m.state = cart.StateMerged
	h.m.dropQuote()
	h.m.touch(propUTC(h.now))
	at := h.m.last
	wantTarget := targetBefore
	wantTarget.Lines, wantTarget.Quote, wantTarget.Selections = merged, nil, nil
	wantTarget.Version, wantTarget.LastChangedAt = targetBefore.Version+1, at
	if got := target.Snapshot(); !reflect.DeepEqual(got, wantTarget) || len(target.PullEvents()) != 0 {
		t.Fatalf("target after merge = %+v\nwant                %+v", got, wantTarget)
	}
	h.wantEvents("MergeInto")
}
