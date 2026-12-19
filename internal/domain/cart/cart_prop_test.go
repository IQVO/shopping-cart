package cart_test

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
	"github.com/IQVO/shopping-cart/internal/domain/shared"
)

// propModel is the reference model of one Cart: what the aggregate must look like after every
// command, written from the documented rules (cart.go header, ADR decisions H1/H2) and not from the code.
type propModel struct {
	id      cart.ID
	shopper string
	state   cart.State
	lines   []cart.Line
	dest    string
	quote   *cart.DeliveryQuote // the expected Quote(), instants already normalised
	sel     map[int]string      // group -> chosen offerId
	created time.Time
	last    time.Time
	version int64
	loaded  int64
}

func (m *propModel) touch(at time.Time) {
	m.version++
	m.last = at
}

func (m *propModel) dropQuote() { m.quote, m.sel = nil, nil }

func (m *propModel) index(item string) int {
	for i, l := range m.lines {
		if l.CatalogItemID == item {
			return i
		}
	}
	return -1
}

func (m *propModel) offer(group int, id string) (cart.QuotedOffer, bool) {
	if m.quote == nil {
		return cart.QuotedOffer{}, false
	}
	for _, g := range m.quote.Groups {
		for _, o := range g.Offers {
			if g.GroupNo == group && o.OfferID == id {
				return o, true
			}
		}
	}
	return cart.QuotedOffer{}, false
}

func (m *propModel) selections() []cart.Selection {
	var out []cart.Selection
	for g, id := range m.sel {
		out = append(out, cart.Selection{GroupNo: g, OfferID: id})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GroupNo < out[j].GroupNo })
	return out
}

// snapshot is the Snapshot the model predicts.
func (m *propModel) snapshot() cart.Snapshot {
	return cart.Snapshot{
		ID: m.id, ShopperID: m.shopper, State: m.state, Lines: append([]cart.Line(nil), m.lines...), Destination: m.dest,
		Quote: propCopyQuote(m.quote, func(t time.Time) time.Time { return t }), Selections: m.selections(),
		CreatedAt: m.created, LastChangedAt: m.last, Version: m.version,
	}
}

// propHarness drives a real *cart.Cart next to its model, one method per action.
type propHarness struct {
	t   *rapid.T
	cov *modelCoverage
	c   *cart.Cart
	m   propModel
	now time.Time
	gen int
}

var propT0 = time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)

func (h *propHarness) fresh() {
	h.gen++
	shopper := rapid.SampledFrom([]string{"", "shopper-1"}).Draw(h.t, "shopper")
	id := cart.ID(fmt.Sprintf("cart-%d", h.gen))
	c, err := cart.Create(id, shopper, h.now)
	if err != nil {
		h.t.Fatalf("create: %v", err)
	}
	h.c = c
	at := propUTC(h.now)
	h.m = propModel{id: id, state: cart.StateOpen, shopper: shopper, version: 1, created: at, last: at}
}

// tick moves the clock 0..90 minutes plus a sub-microsecond part, in UTC or another zone, so the
// model's own normalisation of every stored instant is exercised.
func (h *propHarness) tick() {
	d := time.Duration(rapid.IntRange(0, 90).Draw(h.t, "tick"))*time.Minute + time.Duration(rapid.IntRange(0, 1999).Draw(h.t, "nanos"))
	h.now = h.now.Add(d)
	if rapid.Bool().Draw(h.t, "zoned") {
		h.now = h.now.In(propZone)
	} else {
		h.now = h.now.UTC()
	}
}

// rare gates the terminal actions: they run on a closed cart always (to prove it is frozen) and on
// an open one one time in four, so runs stay long enough to build state.
func (h *propHarness) rare() bool {
	return h.m.state != cart.StateOpen || rapid.IntRange(0, 3).Draw(h.t, "rare") == 0
}

// propErrLabel names a predicted error for the coverage counters.
func propErrLabel(err error) string {
	labels := []struct {
		err  error
		name string
	}{
		{cart.ErrCartClosed, "closed"}, {shared.ErrValidation, "invalid"}, {cart.ErrQuantityOutOfRange, "qty"},
		{cart.ErrItemNotPurchasable, "notPurchasable"}, {cart.ErrTooManyLines, "tooMany"}, {cart.ErrLineNotFound, "noLine"},
		{cart.ErrNoDestination, "noDest"}, {cart.ErrStaleDeliverySelection, "stale"}, {cart.ErrNotIdle, "notIdle"},
		{cart.ErrMergeTarget, "target"},
	}
	for _, l := range labels {
		if errors.Is(err, l.err) {
			return l.name
		}
	}
	return "ok"
}

// expect checks the error of a command against the model's prediction; a refused command must
// raise no event (state is compared by the invariant after every action). It reports whether
// the command was accepted.
func (h *propHarness) expect(op string, err, want error) bool {
	h.t.Helper()
	h.cov.hit(op + ":" + propErrLabel(want))
	switch {
	case want != nil && !errors.Is(err, want):
		h.t.Fatalf("%s: error = %v, want %v", op, err, want)
	case want == nil && err != nil:
		h.t.Fatalf("%s: unexpected error %v", op, err)
	case want != nil:
		h.wantEvents(op + " (refused)")
	}
	return want == nil
}

// wantEvents pulls the pending events and compares them, whole, with the expected ones.
func (h *propHarness) wantEvents(op string, want ...shared.Event) {
	h.t.Helper()
	if got := h.c.PullEvents(); !reflect.DeepEqual(got, want) && (len(got) > 0 || len(want) > 0) {
		h.t.Fatalf("%s: events = %#v, want %#v", op, got, want)
	}
}

func (h *propHarness) header() shared.Header {
	return shared.Header{Version: h.m.version, At: h.m.last}
}

func (h *propHarness) closedErr() error {
	if h.m.state != cart.StateOpen {
		return cart.ErrCartClosed
	}
	return nil
}

func propValidQty(q int) bool { return q >= 1 && q <= cart.MaxQuantity }

// TestPropCartMatchesModel: any sequence of commands, valid or not, leaves the aggregate equal to the
// reference model (lines, quote, selections, version, instants, state, events), every refused command
// returns the documented error and changes nothing, a closed cart is frozen, Snapshot and Restore never
// share memory with the caller, and Restore(Snapshot()) is the identity after every step, also for a
// snapshot whose instants come back in another zone.
func TestPropCartMatchesModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) { runCartModel(t, nil) })
}

// TestPropCartModelCoverage is the generator check of TestPropCartMatchesModel at rapid's default
// 100 checks (what gremlins runs): every action ran, every refusal kind and every state was reached.
func TestPropCartModelCoverage(t *testing.T) {
	cov := newModelCoverage()
	// Three default-size runs pooled into one count: a merge past MaxLines needs a full target AND a
	// cart holding a line it lacks, which one 100-check run reaches only most of the time.
	for range 3 {
		rapid.Check(t, func(t *rapid.T) { runCartModel(t, cov) })
	}
	t.Logf("outcomes %v states %v", cov.outcomes, cov.states)
	cov.require(t,
		[]string{"OPEN:lines", "OPEN:full", "OPEN:quoted", "OPEN:selected", "OPEN:ready", "OPEN:expired", "CHECKED_OUT", "ABANDONED", "MERGED"},
		"add:ok", "add:closed", "add:invalid", "add:qty", "add:notPurchasable", "add:merged", "add:mergedPast", "add:tooMany",
		"setQty:ok", "setQty:qty", "setQty:noLine", "remove:ok", "remove:noLine", "setDest:ok", "setDest:invalid",
		"quote:ok", "quote:noDest", "quote:invalid", "select:ok", "select:stale", "requote:ok", "requote:invalid",
		"requote:span", "requote:keep", "abandon:ok", "abandon:notIdle", "checkout:ok", "checkout:invalid",
		"merge:ok", "merge:target", "merge:tooMany", "merge:closed", "expiry:boundary",
	)
}

func runCartModel(t *rapid.T, cov *modelCoverage) {
	h := &propHarness{t: t, cov: cov, now: propT0}
	h.fresh()
	actions := map[string]func(*rapid.T){
		"add": h.add, "bulk": h.bulk, "setQty": h.setQty, "remove": h.remove, "setDest": h.setDest,
		"quote": h.quote, "select": h.selectOffer, "requote": h.requote, "abandon": h.abandon,
		"checkout": h.checkout, "merge": h.merge, "merge2": h.merge, "merge3": h.merge, "persist": h.persist, "reset": func(*rapid.T) { h.fresh() },
		"advance": h.advance, "advance2": h.advance, "advance3": h.advance, "advance4": h.advance,
	}
	counted := map[string]func(*rapid.T){"": h.check}
	for name, act := range actions {
		cov.declare(name)
		counted[name] = func(t *rapid.T) { cov.ran(name); act(t) }
	}
	t.Repeat(counted)
}

func (h *propHarness) persist(*rapid.T) {
	h.c.MarkPersisted()
	h.m.loaded = h.m.version
}

// check compares the aggregate with the model and asserts the invariants that hold after any action.
func (h *propHarness) check(t *rapid.T) {
	h.reachStates()
	want := h.m.snapshot()
	if got := h.c.Snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Snapshot() = %+v\nwant         %+v", got, want)
	}
	h.checkGetters(want)
	h.checkReadiness()
	if got, wantIdle := h.c.IdleSince(h.now), !h.now.Before(h.m.last.Add(cart.IdleAfter)); got != wantIdle {
		t.Fatalf("IdleSince(%v) = %v, want %v (last change %v)", h.now, got, wantIdle, h.m.last)
	}
	h.checkRestore(want)
}

func (h *propHarness) checkGetters(want cart.Snapshot) {
	c := h.c
	got := cart.Snapshot{
		ID: c.ID(), ShopperID: c.ShopperID(), State: c.State(), Lines: c.Lines(), Destination: c.DestinationPostalPrefix(),
		Quote: c.Quote(), Selections: c.Selections(), CreatedAt: c.CreatedAt(), LastChangedAt: c.LastChangedAt(), Version: c.Version(),
	}
	if !reflect.DeepEqual(got, want) || c.LoadedVersion() != h.m.loaded {
		h.t.Fatalf("getters = %+v (loaded %d)\nwant      %+v (loaded %d)", got, c.LoadedVersion(), want, h.m.loaded)
	}
	// The getters hand out copies: scribbling over them changes nothing.
	s := c.Snapshot()
	propScribble(&s)
	if again := c.Snapshot(); !reflect.DeepEqual(again, want) {
		h.t.Fatalf("a caller changed the cart through Snapshot(): %+v", again)
	}
}

// checkRestore: Restore accepts every state the commands reach, normalises instants that come back
// in another zone, and keeps no reference to the snapshot it was given.
func (h *propHarness) checkRestore(want cart.Snapshot) {
	in := propCopySnapshot(want, propRezone)
	r, err := cart.Restore(in)
	if err != nil {
		h.t.Fatalf("Restore(Snapshot()) failed: %v\nsnapshot: %+v", err, in)
	}
	propScribble(&in)
	if got := r.Snapshot(); !reflect.DeepEqual(got, want) || r.LoadedVersion() != want.Version || len(r.PullEvents()) != 0 {
		h.t.Fatalf("Restore(Snapshot()) is not the identity:\n got %+v (loaded %d)\nwant %+v", got, r.LoadedVersion(), want)
	}
}

func (h *propHarness) reachStates() {
	m := &h.m
	if m.state != cart.StateOpen {
		h.cov.reach(string(m.state))
		return
	}
	if len(m.lines) > 0 {
		h.cov.reach("OPEN:lines")
	}
	if len(m.lines) == cart.MaxLines {
		h.cov.reach("OPEN:full")
	}
	if m.quote != nil && len(m.quote.Groups) > 0 {
		h.cov.reach("OPEN:quoted")
	}
	if len(m.sel) > 0 {
		h.cov.reach("OPEN:selected")
	}
	switch r := h.c.Readiness(h.now); {
	case r.Ready:
		h.cov.reach("OPEN:ready")
	case r.AllGroupsSelected:
		h.cov.reach("OPEN:expired")
	}
}

// checkReadiness: ready exactly when every group of the quote has a selection and no selected
// offer has reached its expiry at the current instant.
func (h *propHarness) checkReadiness() {
	got := h.c.Readiness(h.now)
	want := cart.CheckoutReadiness{NoOfferExpired: true}
	if h.m.quote != nil && len(h.m.quote.Groups) > 0 {
		want.AllGroupsSelected = true
		for _, g := range h.m.quote.Groups {
			o, chosen := h.m.offer(g.GroupNo, h.m.sel[g.GroupNo])
			if !chosen {
				want.AllGroupsSelected = false
				continue
			}
			if !h.now.Before(o.ExpiresAt) {
				want.NoOfferExpired = false
			}
		}
		want.Ready = want.AllGroupsSelected && want.NoOfferExpired
	}
	if got != want {
		h.t.Fatalf("Readiness(%v) = %+v, want %+v", h.now, got, want)
	}
}
