package usecases_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/adapters/outbound/memory"
	"github.com/IQVO/shopping-cart/internal/application/usecases"
)

// Replay properties of the two read models fed by consumed facts (class C): PurchasabilityView
// (catalogue and price facts) and EstimateView (charge schedule and tax table). ADR 0003 says no
// cross-key ordering is guaranteed, and every fact is version-guarded or a one-way flag, so the
// final view must not depend on the arrival order, and a redelivered CloudEvents id must do nothing.

// rpFact is one consumed fact.
type rpFact struct {
	id, kind, item string
	version, value int64
}

func rpFacts(t *rapid.T) []rpFact {
	var out []rpFact
	n := 0
	add := func(f rpFact) {
		n++
		f.id = fmt.Sprintf("ce-%d", n)
		out = append(out, f)
	}
	for _, item := range svcItems {
		for range rapid.IntRange(0, 2).Draw(t, "created") {
			add(rpFact{kind: "created", item: item})
		}
		if rapid.IntRange(0, 3).Draw(t, "discontinued") == 0 {
			add(rpFact{kind: "discontinued", item: item})
		}
		// Price facts of one item carry distinct versions (pricing's per-item sequence).
		for _, v := range rapid.Permutation([]int64{1, 2, 3, 4}).Draw(t, "priceVersions")[:rapid.IntRange(0, 4).Draw(t, "prices")] {
			kind := rapid.SampledFrom([]string{"price", "price", "withdrawn"}).Draw(t, "priceKind")
			add(rpFact{kind: kind, item: item, version: v, value: rapid.Int64Range(0, 5000).Draw(t, "minor")})
		}
	}
	for _, v := range rapid.Permutation([]int64{1, 2, 3}).Draw(t, "scheduleVersions")[:rapid.IntRange(0, 3).Draw(t, "schedules")] {
		add(rpFact{kind: "schedule", version: v, value: rapid.Int64Range(0, 900).Draw(t, "charge")})
	}
	for _, v := range rapid.Permutation([]int64{1, 2, 3}).Draw(t, "tableVersions")[:rapid.IntRange(0, 3).Draw(t, "tables")] {
		add(rpFact{kind: "tax", version: v, value: rapid.Int64Range(0, 2500).Draw(t, "rate")})
	}
	return out
}

func rpApply(t *rapid.T, c usecases.Consumer, f rpFact) {
	ctx := context.Background()
	m := usecases.Meta{EventID: f.id, Type: f.kind, At: svcT0}
	var err error
	switch f.kind {
	case "created":
		err = c.ApplyCatalogItemCreated(ctx, m, usecases.CatalogItemCreated{CatalogItemID: f.item})
	case "discontinued":
		err = c.ApplyCatalogItemDiscontinued(ctx, m, usecases.CatalogItemDiscontinued{CatalogItemID: f.item})
	case "price":
		err = c.ApplyItemPriceChanged(ctx, m, usecases.ItemPriceChanged{CatalogItemID: f.item, Currency: "USD", EffectivePriceMinor: f.value, Version: f.version})
	case "withdrawn":
		err = c.ApplyItemPriceWithdrawn(ctx, m, usecases.ItemPriceWithdrawn{CatalogItemID: f.item, Version: f.version})
	case "schedule":
		err = c.ApplyDeliveryChargeScheduleChanged(ctx, m, usecases.DeliveryChargeScheduleChanged{Version: f.version,
			Tiers: []usecases.TierCharge{{Tier: "STANDARD", ChargeMinor: f.value, FreeOverMinor: 10000}}})
	default:
		err = c.ApplyTaxTableChanged(ctx, m, usecases.TaxTableChanged{Version: f.version,
			Bands: []usecases.TaxBand{{PostalPrefixFrom: "0", PostalPrefixTo: "9", RateBasisPoints: int(f.value)}}})
	}
	if err != nil {
		t.Fatalf("apply %+v: %v", f, err)
	}
}

// rpView is the observable state of both read models.
type rpView struct {
	Items    map[string]svcItem
	Schedule int64 // version*1e6 + charge, 0 when none
	Tax      int64 // version*1e6 + rate, 0 when none
	Inbox    int
}

func rpReplay(t *rapid.T, facts []rpFact) rpView {
	clock := memory.NewClock(svcT0)
	store := memory.NewStore(clock)
	deps := usecases.Deps{Items: store.Items(), Schedules: store.Schedules(), TaxTables: store.TaxTables(),
		Inbox: store.Inbox(), Outbox: store.Outbox(), UoW: store.UnitOfWork(), Clock: clock}
	c := usecases.Consumer{Deps: deps}
	for _, f := range facts {
		rpApply(t, c, f)
	}
	ctx := context.Background()
	got, err := store.Items().GetMany(ctx, svcItems)
	if err != nil {
		t.Fatal(err)
	}
	v := rpView{Items: map[string]svcItem{}, Inbox: store.Counts().Inbox}
	for id, it := range got {
		v.Items[id] = svcItem{catalogued: it.Catalogued, discontinued: it.Discontinued, priced: it.Priced, priceVersion: it.PriceVersion, price: it.PriceMinor}
		if it.Priced && it.Currency != "USD" || !it.Priced && it.Currency != "" {
			t.Fatalf("item %s: priced %v with currency %q", id, it.Priced, it.Currency)
		}
	}
	if s, err := store.Schedules().Current(ctx); err == nil {
		v.Schedule = s.Version*1e6 + s.Tiers["STANDARD"].ChargeMinor
	}
	if tt, err := store.TaxTables().Current(ctx); err == nil {
		v.Tax = tt.Version*1e6 + int64(tt.Bands[0].RateBasisPoints)
	}
	return v
}

// rpExpected is the reference: flags are one-way, the highest version of each versioned fact wins.
func rpExpected(facts []rpFact) rpView {
	v := rpView{Items: map[string]svcItem{}}
	ids := map[string]bool{}
	for _, f := range facts {
		ids[f.id] = true
		it := v.Items[f.item]
		switch {
		case f.kind == "created":
			it.catalogued = true
		case f.kind == "discontinued":
			it.discontinued = true
		case (f.kind == "price" || f.kind == "withdrawn") && f.version > it.priceVersion:
			it.priced, it.priceVersion, it.price = f.kind == "price", f.version, 0
			if it.priced {
				it.price = f.value
			}
		case f.kind == "schedule" && f.version*1e6 > v.Schedule-v.Schedule%1e6:
			v.Schedule = f.version*1e6 + f.value
		case f.kind == "tax" && f.version*1e6 > v.Tax-v.Tax%1e6:
			v.Tax = f.version*1e6 + f.value
		}
		if f.item != "" {
			v.Items[f.item] = it
		}
	}
	v.Inbox = len(ids)
	return v
}

// TestPropConsumedFactsReplayToTheSameViews: the read models after a stream of consumed facts equal
// the reference (one-way flags, highest version wins); a different arrival order with redelivered
// CloudEvents ids (some redelivered BEFORE their first copy would have arrived) gives the same views.
func TestPropConsumedFactsReplayToTheSameViews(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		facts := rpFacts(t)
		want := rpExpected(facts)
		if got := rpReplay(t, facts); !reflect.DeepEqual(got, want) {
			t.Fatalf("in order: views = %+v\nwant           %+v", got, want)
		}
		shuffled := rapid.Permutation(facts).Draw(t, "order")
		for range rapid.IntRange(0, len(facts)).Draw(t, "redeliveries") {
			dup := rapid.SampledFrom(facts).Draw(t, "dup")
			at := rapid.IntRange(0, len(shuffled)).Draw(t, "at")
			shuffled = append(shuffled[:at:at], append([]rpFact{dup}, shuffled[at:]...)...)
		}
		if got := rpReplay(t, shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("reordered with redeliveries: views = %+v\nwant                          %+v", got, want)
		}
	})
}
