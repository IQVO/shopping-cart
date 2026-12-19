package usecases_test

import (
	"fmt"
	"sort"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/application/usecases"
	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// Set-up and the advance action of the cart service model test. Uniform random use cases close most
// carts early (a CheckoutCompleted or an idle sweep is terminal) and rarely find a purchasable item,
// so the deep states (a quoted cart with selections, a quantity change of an existing line) would be
// rare at rapid's default 100 checks. advance runs the next legal step of one OPEN cart through the
// same checked use-case calls as the random actions.

// stock makes the first two items purchasable through the consumed facts (checked like any fact).
func (h *svcHarness) stock() {
	for i, item := range svcItems[:2] {
		for _, kind := range []string{"created", "price"} {
			id := fmt.Sprintf("seed-%d-%s", i, kind)
			m := usecases.Meta{EventID: id, Type: kind, At: h.clock.Now()}
			c := usecases.Consumer{Deps: h.deps}
			var err error
			if kind == "created" {
				err = c.ApplyCatalogItemCreated(h.ctx, m, usecases.CatalogItemCreated{CatalogItemID: item})
			} else {
				err = c.ApplyItemPriceChanged(h.ctx, m, usecases.ItemPriceChanged{CatalogItemID: item, Currency: "USD", EffectivePriceMinor: 100 * int64(i+1), Version: 1})
			}
			if err != nil {
				h.t.Fatalf("seed %s: %v", id, err)
			}
			h.facts = append(h.facts, id)
			h.applyFact(kind, item, 1, 100*int64(i+1))
		}
	}
}

// openCarts lists the OPEN model carts in id order.
func (h *svcHarness) openCarts() []string {
	var ids []string
	for id, c := range h.carts {
		if c.state == cart.StateOpen {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (h *svcHarness) advance(t *rapid.T) {
	ids := h.openCarts()
	if len(ids) == 0 {
		h.create(t)
		return
	}
	id := rapid.SampledFrom(ids).Draw(t, "advanceCart")
	c := h.carts[id]
	switch {
	case len(c.lines) == 0 || len(c.lines) < 2 && rapid.Bool().Draw(t, "moreLines"):
		h.addTo(t, id, rapid.SampledFrom(svcItems[:2]).Draw(t, "advanceItem"), rapid.IntRange(1, 3).Draw(t, "advanceQty"))
	case c.dest == "":
		h.setDestTo(t, id, "787")
	case len(c.offers) == 0:
		h.quoteTo(t, id, "k-1", rapid.SampledFrom([]string{"ok", "ok", "ok", "ok", "down", "broken"}).Draw(t, "firstAnswer"))
	default:
		h.advanceQuoted(t, id, c)
	}
}

func (h *svcHarness) advanceQuoted(t *rapid.T, id string, c *svcCart) {
	for g := 1; g <= len(c.offers); g++ {
		if _, ok := c.sel[g]; !ok {
			h.selectIn(t, id, g, rapid.SampledFrom(c.offers[g]).Draw(t, "advanceOffer"))
			return
		}
	}
	switch rapid.IntRange(0, 4).Draw(t, "advanceNext") {
	case 0:
		h.setQtyOf(t, id, c.lines[0].CatalogItemID, rapid.IntRange(1, 5).Draw(t, "advanceSetQty"))
	case 1:
		h.removeFrom(t, id, c.lines[len(c.lines)-1].CatalogItemID)
	case 2:
		h.quoteTo(t, id, "k-2", rapid.SampledFrom([]string{"ok", "down", "broken"}).Draw(t, "advanceAnswer"))
	case 3:
		h.mergeInto(t, id)
	default:
		h.selectIn(t, id, 1, c.offers[1][len(c.offers[1])-1])
	}
}

// mergeInto merges the cart into another OPEN cart of a shopper when there is one.
func (h *svcHarness) mergeInto(t *rapid.T, src string) {
	var targets []string
	for _, id := range h.openCarts() {
		if id != src && h.carts[id].shopper != "" {
			targets = append(targets, id)
		}
	}
	if len(targets) == 0 {
		h.create(t)
		return
	}
	h.mergeOp(src, rapid.SampledFrom(targets).Draw(t, "advanceTarget"))
}
