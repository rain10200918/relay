package pricing

import (
	"errors"
	"math"
	"strings"
	"testing"

	"relay/internal/dto"
)

func videoProduct() Product {
	return Product{Media: "video", Available: true, Supported: true, Ratio: "16:9", MinSeconds: 4, MaxSeconds: 30,
		MaxImages: 30, MaxVideos: 2, MaxAudios: 10, Billing: "per_second", Unit: 500000, StepMS: 1000, InputUnit: 100000, InputStepMS: 1000}
}

func TestQuoteRoundsEachClipIndependently(t *testing.T) {
	p := videoProduct()
	in := dto.Input{Prompt: "日落", Duration: 10, Refs: []dto.Reference{{Type: "video"}, {Type: "image"}, {Type: "video"}, {Type: "audio"}}}
	q, err := p.Quote(in, []int64{2100, 0, 3200, 800})
	if err != nil {
		t.Fatal(err)
	}
	want := Quote{Authorized: 5700000, Unit: 500000, Output: 5000000, Input: 700000, InputMS: 5300, Ratio: "16:9"}
	if q != want {
		t.Fatalf("got %+v, want %+v", q, want)
	}
	for _, d := range [][]int64{{2100, 0, 3200}, {0, 0, 3200, 800}, {2100, 0, 15001, 800}} {
		if _, err := p.Quote(in, d); !errors.Is(err, ErrFile) {
			t.Errorf("durations %v accepted: %v", d, err)
		}
	}
}

func TestBillingUnitsAndDefaults(t *testing.T) {
	p := videoProduct()
	in := dto.Input{Prompt: "portrait", Ratio: "9:16", Duration: 8}
	p.Billing = "per_video"
	q, err := p.Quote(in, nil)
	if err != nil || q.Authorized != p.Unit || q.Ratio != in.Ratio {
		t.Fatalf("per-video %+v %v", q, err)
	}
	p = Product{Media: "image", Supported: true, Available: true, Billing: "per_image", Ratio: "1:1", Unit: 200000}
	normalized, err := p.Normalize(dto.Input{Prompt: "portrait", Route: "standard", Mode: "generate"}, Image)
	if err != nil || normalized.Count != 1 || normalized.Ratio != "" || normalized.Route != "" || normalized.Mode != "" {
		t.Fatalf("image %+v %v", normalized, err)
	}
	q, err = p.Quote(normalized, nil)
	if err != nil || q.Ratio != "1:1" || q.Authorized != 200000 {
		t.Fatalf("image %+v %v", q, err)
	}
	if _, err = p.Normalize(normalized, Video); !errors.Is(err, ErrSpec) {
		t.Fatal("image model accepted for video")
	}
	normalized.Count = 2
	if _, err = p.Normalize(normalized, Image); !errors.Is(err, ErrSpec) {
		t.Fatal("multiple images accepted")
	}
}

func TestSaleLine(t *testing.T) {
	for _, tc := range []struct{ ms, step, floor, unit, want int64 }{
		{1500, 1000, 0, 3, 6}, {1500, 500, 0, 3, 5}, {1, 10, 1501, 1000, 1510},
		{1000, 1000, 0, math.MaxInt64, math.MaxInt64}, {500, 1, 0, 1, 1}, {499, 1, 0, 1, 0},
	} {
		got, err := seconds(tc.ms, tc.step, tc.floor, tc.unit)
		if err != nil || got != tc.want {
			t.Errorf("%+v got %d %v", tc, got, err)
		}
	}
	if _, err := seconds(2000, 1000, 0, math.MaxInt64); !errors.Is(err, ErrPrice) {
		t.Error("overflow accepted")
	}
	p := videoProduct()
	p.Billing = "per_video"
	p.Unit = math.MaxInt64
	if _, err := p.Quote(dto.Input{Refs: []dto.Reference{{Type: "video"}}}, []int64{10}); !errors.Is(err, ErrPrice) {
		t.Error("sum overflow accepted")
	}
}

func TestReferencesAndSpec(t *testing.T) {
	p := videoProduct()
	ref := dto.Reference{ID: "fc0be9df-2244-4d89-b581-53e46afb9790", Type: "video", Role: "reference_video"}
	if err := p.CheckReferences([]dto.Reference{ref, ref}); err != nil {
		t.Fatal(err)
	}
	for _, refs := range [][]dto.Reference{
		{ref, ref, ref}, {{ID: ref.ID, Type: "image", Role: ref.Role}},
		{{ID: "bad", Type: ref.Type, Role: ref.Role}}, {{ID: ref.ID, Type: "other", Role: "reference_other"}},
	} {
		if !errors.Is(p.CheckReferences(refs), ErrReference) {
			t.Errorf("references accepted: %+v", refs)
		}
	}
	for _, in := range []dto.Input{{Duration: 31}, {Duration: 2}, {Duration: 4, Count: 1}} {
		if _, err := p.Normalize(in, Video); !errors.Is(err, ErrSpec) {
			t.Errorf("unexpected accepted %+v", in)
		}
	}
	negative := int64(-1)
	for _, in := range []dto.Input{
		{Prompt: "  "}, {Prompt: strings.Repeat("你", 4001)}, {Prompt: "ok", Max: &negative},
		{Prompt: "ok", Refs: make([]dto.Reference, 129)}, {Prompt: "ok", Mode: "edit"}, {Prompt: "ok", Route: "fast"},
	} {
		if !errors.Is(Validate(in), ErrInvalid) {
			t.Error("invalid request accepted")
		}
	}
	if err := Validate(dto.Input{Prompt: strings.Repeat("你", 4000)}); err != nil {
		t.Error(err)
	}
}

func TestPokooReferenceLimitAndDiscreteDurations(t *testing.T) {
	p := videoProduct()
	p.Durations = []int{5, 6, 8, 10, 12, 15, 20, 25, 30}
	p.MaxReferences = 1
	if _, err := p.Normalize(dto.Input{Duration: 7}, Video); !errors.Is(err, ErrSpec) {
		t.Fatal("gap accepted")
	}
	if _, err := p.Normalize(dto.Input{Duration: 10}, Video); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckReferences([]dto.Reference{{Type: "video"}, {Type: "image"}}); !errors.Is(err, ErrReference) {
		t.Fatal("reference cap bypass")
	}
}
