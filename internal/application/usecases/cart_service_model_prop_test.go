package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/adapters/kafka/cloudevents"
	"github.com/IQVO/shopping-cart/internal/adapters/outbound/kafka"
	"github.com/IQVO/shopping-cart/internal/adapters/outbound/memory"
	"github.com/IQVO/shopping-cart/internal/application/ports"
	"github.com/IQVO/shopping-cart/internal/application/usecases"
	"github.com/IQVO/shopping-cart/internal/application/views"
	"github.com/IQVO/shopping-cart/internal/domain/cart"
	"github.com/IQVO/shopping-cart/internal/domain/shared"
)

// The model-based test of the cart service: every use case (commands, the two policies, the consumed
// facts and the query) runs over the in-memory adapters next to a deliberately simple model of the
// whole context (carts by id, the purchasability view, the consumed CloudEvents ids). After every step
// the stored carts and the published events must equal the model; every published event goes through
// the real Kafka encoder and cloudevents.Decode, so type, subject and count are checked on the wire.

// svcCart is the model of one stored cart.
type svcCart struct {
	shopper string
	state   cart.State
	lines   []cart.Line
	dest    string
	offers  map[int][]string // the quote: group -> offer ids; nil when there is none
	sel     map[int]string
	version int64
	last    time.Time
}

// svcItem is the model of one PurchasabilityView row.
type svcItem struct {
	catalogued, discontinued, priced bool
	priceVersion, price              int64
}

func (i svcItem) purchasable() bool { return i.catalogued && !i.discontinued && i.priced }

// svcEvent is one event the model expects on the wire.
type svcEvent struct {
	name, subject string
	version       int64
}

type svcHarness struct {
	t      *rapid.T
	cov    *modelCoverage
	ctx    context.Context
	store  *memory.Store
	clock  *memory.Clock
	quoter *memory.Quoter
	deps   usecases.Deps
	enc    *kafka.Encoder

	carts     map[string]*svcCart
	order     []string // every id ever created, in creation order (purged ones stay, as unknown ids)
	items     map[string]*svcItem
	claimed   map[string]bool // consumed CloudEvents ids
	facts     []string        // ids of consumed item facts, for redelivery
	checkouts []string        // ids of consumed CheckoutCompleted facts, for redelivery
	want      []svcEvent      // published events the model expects, in order
	seen      int             // outbox events already checked
	minted    int
}

var (
	svcT0    = time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)
	svcItems = []string{"item-a", "item-b", "item-c"}
)

func newSvcHarness(t *rapid.T, cov *modelCoverage) *svcHarness {
	clock := memory.NewClock(svcT0)
	store := memory.NewStore(clock)
	quoter := &memory.Quoter{}
	h := &svcHarness{
		t: t, cov: cov, ctx: context.Background(), store: store, clock: clock, quoter: quoter,
		carts: map[string]*svcCart{}, items: map[string]*svcItem{}, claimed: map[string]bool{},
		deps: usecases.Deps{
			Carts: store.Carts(), Items: store.Items(), Schedules: store.Schedules(), TaxTables: store.TaxTables(),
			Quoter: quoter, Inbox: store.Inbox(), Outbox: store.Outbox(), UoW: store.UnitOfWork(), Clock: clock,
			IDs: &memory.SequentialIDs{}, Currency: "USD",
		},
	}
	h.enc = &kafka.Encoder{NewID: func() string { h.minted++; return fmt.Sprintf("ce-%d", h.minted) }}
	for _, it := range svcItems {
		h.items[it] = &svcItem{}
	}
	return h
}

// TestCartServiceModelProp: any sequence of use cases leaves the stored carts, the returned views and
// the published CloudEvents (type, subject, count, order) equal to the model; a redelivered consumed
// event (same CloudEvents id) changes nothing and publishes nothing; refused commands store nothing.
func TestCartServiceModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) { runCartService(t, nil) })
}

// TestCartServiceModelPropCoverage is the generator check of TestCartServiceModelProp at rapid's
// default 100 checks, pooled over three runs (a merge, a purge and a redelivered checkout each need
// a few steps of set-up).
func TestCartServiceModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 3 {
		rapid.Check(t, func(t *rapid.T) { runCartService(t, cov) })
	}
	t.Logf("outcomes %v states %v", cov.outcomes, cov.states)
	cov.require(t, []string{"OPEN:lines", "OPEN:quoted", "OPEN:selected", "CHECKED_OUT", "ABANDONED", "MERGED", "purged"},
		"create:ok", "create:invalid", "add:ok", "add:notFound", "add:notPurchasable", "add:closed", "add:qty",
		"setQty:ok", "setQty:noLine", "remove:ok", "setDest:ok", "setDest:invalid", "quote:ok", "quote:noDest",
		"quote:upstream", "quote:invalid", "select:ok", "select:stale", "merge:ok", "merge:target", "merge:notFound",
		"abandon:some", "abandon:none", "checkout:ok", "checkout:closed", "checkout:unknown", "checkout:redelivered",
		"fact:ok", "fact:redelivered", "fact:stale", "purge:some", "get:ok", "get:notFound",
	)
}

func runCartService(t *rapid.T, cov *modelCoverage) {
	h := newSvcHarness(t, cov)
	h.stock()
	actions := map[string]func(*rapid.T){
		"advance": h.advance, "advance2": h.advance, "advance3": h.advance, "advance4": h.advance,
		"create": h.create, "create2": h.create, "fact": h.fact, "fact2": h.fact, "add": h.add, "add2": h.add,
		"setQty": h.setQty, "remove": h.remove, "setDest": h.setDest, "quote": h.quote, "select": h.selectOffer,
		"merge": h.merge, "idle": h.idle, "checkout": h.checkoutFact, "purge": h.purge, "get": h.get,
	}
	counted := map[string]func(*rapid.T){"": h.check}
	for name, act := range actions {
		cov.declare(name)
		counted[name] = func(t *rapid.T) { cov.ran(name); act(t) }
	}
	t.Repeat(counted)
}

// pick draws a known cart id (most of the time) or an id that never existed.
func (h *svcHarness) pick(t *rapid.T, label string) string {
	if len(h.order) == 0 || rapid.IntRange(0, 9).Draw(t, label+"Unknown") == 0 {
		return "cart-missing"
	}
	return rapid.SampledFrom(h.order).Draw(t, label)
}

// open returns the model cart or the error the service must answer for a missing one.
func (h *svcHarness) open(id string) (*svcCart, error) {
	c, ok := h.carts[id]
	if !ok {
		return nil, ports.ErrNotFound
	}
	if c.state != cart.StateOpen {
		return c, cart.ErrCartClosed
	}
	return c, nil
}

func (h *svcHarness) at() time.Time { return h.clock.Now().UTC().Truncate(time.Microsecond) }

func (h *svcHarness) touch(c *svcCart) {
	c.version++
	c.last = h.at()
}

func (h *svcHarness) emit(name, subject string) {
	h.want = append(h.want, svcEvent{name: name, subject: subject, version: h.carts[subject].version})
}

func svcLabel(err error) string {
	labels := []struct {
		err  error
		name string
	}{
		{ports.ErrNotFound, "notFound"}, {cart.ErrCartClosed, "closed"}, {shared.ErrValidation, "invalid"},
		{cart.ErrQuantityOutOfRange, "qty"}, {cart.ErrItemNotPurchasable, "notPurchasable"}, {cart.ErrLineNotFound, "noLine"},
		{cart.ErrNoDestination, "noDest"}, {cart.ErrStaleDeliverySelection, "stale"}, {cart.ErrMergeTarget, "target"},
		{cart.ErrTooManyLines, "tooMany"}, {errSvcUpstream, "upstream"},
	}
	for _, l := range labels {
		if errors.Is(err, l.err) {
			return l.name
		}
	}
	return "ok"
}

// expect compares a use case's error with the prediction and, when accepted, its returned view
// with the model of cart id.
func (h *svcHarness) expect(op string, v views.Cart, err, want error, id string) bool {
	h.t.Helper()
	h.cov.hit(op + ":" + svcLabel(want))
	switch {
	case want != nil && !errors.Is(err, want):
		h.t.Fatalf("%s(%s): error = %v, want %v", op, id, err, want)
	case want == nil && err != nil:
		h.t.Fatalf("%s(%s): unexpected error %v", op, id, err)
	case want == nil:
		h.checkView(op, id, v)
	}
	return want == nil
}

// check is the invariant: every model cart is stored as modelled, a purged or never-created id is
// not found, and the outbox holds exactly the expected events.
func (h *svcHarness) check(t *rapid.T) {
	for _, id := range append(slices.Clone(h.order), "cart-missing") {
		v, err := usecases.GetCart{Deps: h.deps}.Execute(h.ctx, id)
		c, ok := h.carts[id]
		switch {
		case !ok && !errors.Is(err, ports.ErrNotFound):
			t.Fatalf("GetCart(%s) of a missing cart = %v, want not found", id, err)
		case ok && err != nil:
			t.Fatalf("GetCart(%s): %v", id, err)
		case ok:
			h.checkView("GetCart", id, v)
			h.reach(c)
		}
	}
	h.checkOutbox()
}

func (h *svcHarness) reach(c *svcCart) {
	if c.state != cart.StateOpen {
		h.cov.reach(string(c.state))
		return
	}
	if len(c.lines) > 0 {
		h.cov.reach("OPEN:lines")
	}
	if len(c.offers) > 0 {
		h.cov.reach("OPEN:quoted")
	}
	if len(c.sel) > 0 {
		h.cov.reach("OPEN:selected")
	}
}

// svcView is the part of views.Cart the model predicts.
type svcView struct {
	ID, Shopper, Dest string
	State             cart.State
	Lines             []cart.Line
	Offers            map[int][]string
	Sel               map[int]string
	Version           int64
	Last              time.Time
	ItemsMinor        int64
	Currency          string
}

func (h *svcHarness) modelView(id string) svcView {
	c := h.carts[id]
	var items int64
	for _, l := range c.lines {
		if it := h.items[l.CatalogItemID]; it != nil && it.priced {
			items += it.price * int64(l.Quantity)
		}
	}
	return svcView{
		ID: id, Shopper: c.shopper, Dest: c.dest, State: c.state, Lines: slices.Clone(c.lines),
		Offers: c.offers, Sel: c.sel, Version: c.version, Last: c.last, ItemsMinor: items, Currency: "USD",
	}
}

func svcViewOf(v views.Cart) svcView {
	out := svcView{
		ID: v.CartID, Shopper: v.ShopperID, Dest: v.DestinationPostalPrefix, State: v.State, Lines: v.Lines,
		Version: v.Version, Last: v.LastChangedAt, ItemsMinor: v.Estimate.ItemsMinor, Currency: v.Estimate.Currency,
	}
	if q := v.DeliveryQuote; q != nil {
		out.Offers = map[int][]string{}
		for _, g := range q.Groups {
			out.Offers[g.GroupNo] = []string{}
			for _, o := range g.Offers {
				out.Offers[g.GroupNo] = append(out.Offers[g.GroupNo], o.OfferID)
			}
		}
	}
	if len(v.Selections) > 0 {
		out.Sel = map[int]string{}
		for _, s := range v.Selections {
			out.Sel[s.GroupNo] = s.OfferID
		}
	}
	return out
}

func (h *svcHarness) checkView(op, id string, v views.Cart) {
	h.t.Helper()
	got, want := svcViewOf(v), h.modelView(id)
	if !reflect.DeepEqual(got, want) || v.Estimate.TotalMinor != got.ItemsMinor {
		h.t.Fatalf("%s(%s): view = %+v (total %d)\nwant            %+v", op, id, got, v.Estimate.TotalMinor, want)
	}
}

// checkOutbox compares the events appended since the last check with the model, then encodes them
// with the real Kafka encoder and decodes the bytes as CloudEvents 1.0.
func (h *svcHarness) checkOutbox() {
	all := h.store.Outbox().Events()
	if len(all) != len(h.want) {
		h.t.Fatalf("outbox holds %d events, want %d: %v", len(all), len(h.want), h.want)
	}
	fresh := all[h.seen:]
	msgs, err := h.enc.Encode(fresh...)
	if err != nil {
		h.t.Fatalf("encode: %v", err)
	}
	for i, m := range msgs {
		want := h.want[h.seen+i]
		ev, err := cloudevents.Decode(m.Value)
		if err != nil {
			h.t.Fatalf("event %d is not a CloudEvent: %v", h.seen+i, err)
		}
		if ev.Type() != "com.retailnetwork.storefront.shopping-cart.cart."+want.name || ev.Subject() != want.subject ||
			ev.ID() != m.EventID || fresh[i].AggregateVersion() != want.version || m.Topic != kafka.Topic {
			h.t.Fatalf("event %d = %s %s v%d (id %s, topic %s), want %+v", h.seen+i, ev.Type(), ev.Subject(),
				fresh[i].AggregateVersion(), ev.ID(), m.Topic, want)
		}
	}
	h.seen = len(all)
}

// svcSortedOpenIdle lists the OPEN model carts idle at the clock, oldest change first (then id).
func (h *svcHarness) svcSortedOpenIdle() []string {
	cutoff := h.clock.Now().Add(-cart.IdleAfter)
	var ids []string
	for id, c := range h.carts {
		if c.state == cart.StateOpen && !c.last.After(cutoff) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := h.carts[ids[i]], h.carts[ids[j]]
		if !a.last.Equal(b.last) {
			return a.last.Before(b.last)
		}
		return ids[i] < ids[j]
	})
	return ids
}
