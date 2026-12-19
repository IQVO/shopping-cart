package usecases_test

import (
	"fmt"
	"slices"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/application/ports"
	"github.com/IQVO/shopping-cart/internal/application/usecases"
	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// The lifecycle actions of the cart service model test: merge, the two policies, the consumed
// CheckoutCompleted fact and the query.

// mergeRule is MergeInto's rule: both carts exist (both are loaded before the domain decides), the
// source is OPEN, the target is another OPEN cart of a shopper, and a guest source or one of the
// same shopper.
func (h *svcHarness) mergeRule(src, dst string) error {
	s, sok := h.carts[src]
	d, dok := h.carts[dst]
	switch {
	case !sok || !dok:
		return ports.ErrNotFound
	case s.state != cart.StateOpen:
		return cart.ErrCartClosed
	case src == dst, d.shopper == "", s.shopper != "" && s.shopper != d.shopper, d.state != cart.StateOpen:
		return cart.ErrMergeTarget
	}
	return nil
}

func (h *svcHarness) merge(t *rapid.T) {
	h.tick(t)
	src, dst := h.pick(t, "source"), h.pick(t, "target")
	h.mergeOp(src, dst)
}

func (h *svcHarness) mergeOp(src, dst string) {
	h.t.Helper()
	want := h.mergeRule(src, dst)
	if want == nil {
		s, d := h.carts[src], h.carts[dst]
		for _, l := range s.lines {
			if i := slices.IndexFunc(d.lines, func(x cart.Line) bool { return x.CatalogItemID == l.CatalogItemID }); i >= 0 {
				d.lines[i].Quantity = min(d.lines[i].Quantity+l.Quantity, cart.MaxQuantity)
			} else {
				d.lines = append(d.lines, l)
			}
		}
		d.offers, d.sel, s.offers, s.sel = nil, nil, nil, nil
		s.state = cart.StateMerged
		h.touch(s)
		h.touch(d)
	}
	v, err := usecases.MergeInto{Deps: h.deps}.Execute(h.ctx, src, dst)
	h.expect("merge", v, err, want, dst)
}

// idle moves the clock (sometimes past the 30-day idle bound) and runs the AbandonInactive policy.
func (h *svcHarness) idle(t *rapid.T) {
	jump := rapid.SampledFrom([]time.Duration{0, time.Hour, cart.IdleAfter - time.Hour, cart.IdleAfter, cart.IdleAfter + time.Hour}).Draw(t, "jump")
	h.clock.Advance(jump)
	limit := rapid.IntRange(1, 3).Draw(t, "limit")
	due := h.svcSortedOpenIdle()
	if len(due) > limit {
		due = due[:limit]
	}
	for _, id := range due {
		c := h.carts[id]
		c.state = cart.StateAbandoned
		h.touch(c)
		h.emit("CartAbandoned", id)
	}
	n, err := usecases.AbandonInactive{Deps: h.deps}.Execute(h.ctx, limit)
	if err != nil || n != len(due) {
		t.Fatalf("AbandonInactive(%d) = %d, %v; want %d (%v)", limit, n, err, len(due), due)
	}
	h.cov.hit(map[bool]string{true: "abandon:some", false: "abandon:none"}[n > 0])
}

// checkoutFact consumes checkout's CheckoutCompleted for a cart, or redelivers an earlier one.
func (h *svcHarness) checkoutFact(t *rapid.T) {
	h.tick(t)
	id := fmt.Sprintf("checkout-%d", len(h.checkouts)+1)
	redeliver := len(h.checkouts) > 0 && rapid.IntRange(0, 3).Draw(t, "redeliverCheckout") == 0
	if redeliver {
		id = rapid.SampledFrom(h.checkouts).Draw(t, "checkoutID")
	}
	target := h.pick(t, "cart")
	m := usecases.Meta{EventID: id, Type: "CheckoutCompleted", At: h.clock.Now()}
	err := usecases.Consumer{Deps: h.deps}.ApplyCheckoutCompleted(h.ctx, m, usecases.CheckoutCompleted{CartID: target, SessionID: "sess-1"})
	if err != nil {
		t.Fatalf("CheckoutCompleted(%s, %s): %v", id, target, err)
	}
	c, ok := h.carts[target]
	switch {
	case redeliver:
		h.cov.hit("checkout:redelivered")
	case !ok:
		h.cov.hit("checkout:unknown")
	case c.state != cart.StateOpen:
		h.cov.hit("checkout:closed")
	default:
		h.cov.hit("checkout:ok")
		c.state = cart.StateCheckedOut
		h.touch(c)
		h.emit("CartCheckedOut", target)
	}
	if !redeliver {
		h.checkouts = append(h.checkouts, id)
	}
}

// purge runs PurgeAbandonedCarts: closed carts idle 30 days are deleted, lowest id first.
func (h *svcHarness) purge(t *rapid.T) {
	limit := rapid.IntRange(1, 3).Draw(t, "purgeLimit")
	cutoff := h.clock.Now().Add(-cart.IdleAfter)
	var due []string
	for id, c := range h.carts {
		if c.state != cart.StateOpen && !c.last.After(cutoff) {
			due = append(due, id)
		}
	}
	slices.Sort(due)
	if len(due) > limit {
		due = due[:limit]
	}
	n, err := usecases.PurgeAbandonedCarts{Deps: h.deps}.Execute(h.ctx, limit)
	if err != nil || n != len(due) {
		t.Fatalf("PurgeAbandonedCarts(%d) = %d, %v; want %d (%v)", limit, n, err, len(due), due)
	}
	for _, id := range due {
		delete(h.carts, id)
		h.cov.reach("purged")
	}
	if n > 0 {
		h.cov.hit("purge:some")
	}
}

func (h *svcHarness) get(t *rapid.T) {
	id := h.pick(t, "cart")
	var want error
	if _, ok := h.carts[id]; !ok {
		want = ports.ErrNotFound
	}
	v, err := usecases.GetCart{Deps: h.deps}.Execute(h.ctx, id)
	h.expect("get", v, err, want, id)
}
