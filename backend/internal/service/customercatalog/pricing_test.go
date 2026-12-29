package customercatalog

import (
	"context"
	"errors"
	"slices"
	"testing"

	"relay/internal/domain/pricing"
)

type bookReader struct {
	PriceStore
	book pricing.Book
	err  error
}

func (s bookReader) Load(context.Context) (pricing.Book, error) { return s.book, s.err }

func TestCustomerPriceScope(t *testing.T) {
	a, b := video("a", "available"), video("b", "unavailable")
	a.Resolutions = []string{"720P", "720p", "1080P", "4K"}
	b.Resolutions = []string{"480P", "bad field"}
	store := bookReader{book: pricing.Book{
		"seedance-2.6": {Version: 3, Rates: []pricing.Rate{
			{Resolution: "*", Billing: "per_second", UnitMU: 500001},
			{Resolution: "720p", Billing: "per_video", UnitMU: 0},
			{Resolution: "2k", Billing: "per_second", UnitMU: 100},
		}},
	}}
	svc := New(public{"pokoo": {b, a}, "starcreate": {}}, bindings{}).WithPricing(store)
	models, err := svc.Pricing(t.Context())
	if err != nil || len(models) != len(families) || models[0].Version != 3 || models[1].Rates == nil ||
		!slices.Equal(models[0].Resolutions, []string{"480P", "720P", "1080P", "2k", "4K"}) ||
		!slices.Equal(models[0].Visible, []string{"720P", "1080P", "4K"}) {
		t.Fatalf("pricing %v %+v", err, models)
	}
	want := []pricing.Rate{
		{Resolution: "720P", Billing: "per_video", UnitMU: 0},
		{Resolution: "1080P", Billing: "per_second", UnitMU: 500001},
		{Resolution: "4K", Billing: "per_second", UnitMU: 500001},
	}
	got := svc.Read(t.Context())
	if len(got.Data) != 1 || !slices.Equal(got.Data[0].SalePrices, want) {
		t.Fatal(got)
	}
	store.err = errors.New("sensitive pricing error")
	got = svc.WithPricing(store).Read(t.Context())
	if len(got.Data) != 1 || len(got.Data[0].SalePrices) != 0 || len(got.Warnings) != 1 {
		t.Fatal("price outage must not fall back, even with partial prices")
	}
	store.err = nil
	store.book["seedance-2.6"] = pricing.Revision{Rates: []pricing.Rate{{Resolution: "720p", Billing: "per_video", UnitMU: 0}}}
	got = svc.WithPricing(store).Read(t.Context())
	if !slices.Equal(got.Data[0].SalePrices, want[:1]) {
		t.Fatal("unpriced resolution borrowed a price")
	}
	if models, err := New(public{}, bindings{}).WithPricing(store).Pricing(t.Context()); err != nil || models[0].Version != 0 || len(models[0].Rates) != 1 || len(models[0].Visible) > 0 {
		t.Fatal("existing rules disappeared during feed outage")
	}
}
