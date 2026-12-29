package publicstatus

import (
	"slices"
	"testing"
)

func TestStarcreateCatalogDoesNotClaimHealth(t *testing.T) {
	catalog := []byte(`[
		{"model":"STARCREATE_V1","family":"SEEDANCE","displayName":"活动 Seedance 2.5","billingMode":"PER_REQUEST","priceBeans":4E+1,"resolutions":["720p"],"maxVideos":0},
		{"model":"SEEDANCE_26_FLASH_V99","status":"available","successRate":100,"description":"全天稳定运行","maxImages":10,"minDuration":4,"maxDuration":30},
		{"model":"SEEDANCE_SD25_1_PRO"},
		{"model":"WAN_HAPPYWAN_V13","family":"WAN"},
		{"model":"gpt-image-2.6","modelType":"image","family":"GPT_IMAGE","aspectRatios":["1:1"]},
		{"model":"CHANGED_ID","displayName":"Seedance 2.6 新版","family":"SEEDANCE"},
		{"model":"SEEDANCE_SD20_FAST"},{"model":"SEEDANCE_265"},{"model":"gpt-image-2.60"},
		{"model":"mj-v8.2"},{"model":"KLING_45","family":"KLING","displayName":"对比 Seedance 2.5"}
	]`)
	r, err := parseStarcreate(catalog, []byte(`{"status":"available"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"seedance-2.5", "seedance-2.6", "seedance-2.5", "happywan", "gpt-image-2.6", "seedance-2.6"}
	if len(r.Items) != len(want) || r.Warning == "" || r.UpdatedAt != nil || r.WindowMinutes != 0 {
		t.Fatalf("unexpected report %+v", r)
	}
	for i, item := range r.Items {
		if item.Platform != want[i] || item.Status != "unknown" || item.SuccessRate != nil || item.FailRate != nil || item.AvgSeconds != nil || len(item.Buckets) > 0 {
			t.Fatalf("invalid catalog item %+v", item)
		}
	}
	a, b, img := r.Items[0], r.Items[1], r.Items[4]
	if !slices.Equal(a.Prices, []Price{{"720p", 40, "豆 / 次", "4E+1"}}) || a.MaxVideos == nil || *a.MaxVideos != 0 || b.MaxVideos != nil || b.MaxDuration != 30 || img.Media != "image" || !slices.Equal(img.Ratios, []string{"1:1"}) {
		t.Fatal("lost a price or capability")
	}
}

func TestStarcreateReferencePricing(t *testing.T) {
	r, err := parseStarcreate([]byte(`[
		{"model":"SEEDANCE_26_FLASH_V3","currency":"HAPPY_BEANS","billingMode":"PER_REQUEST","videoRequired":true,"priceBeans":31,"resolutionPrices":{"720p":31,"720p_with_video":0.8}},
		{"model":"SEEDANCE_25_PER_SECOND","billingMode":"PER_SECOND","resolutions":["480p","1080p"],"resolutionPrices":{"1080p":7.92,"480p_with_video":1.54,"480p":2.64}},
		{"model":"WAN_HAPPYWAN_SECONDS","priceUnit":"SECOND","resolutionPrices":{"480p_with_video":1,"480p":1}},
		{"model":"gpt-image-2.6","billingMode":"PER_REQUEST","resolutions":["1k","2k"],"resolutionPrices":{"1k":"1","2k":2}}
	]`), nil)
	want := [][]Price{
		{{"720p", 31, "豆 / 次", "31"}, {"720p · 参考视频附加费", 0.8, "豆 / 秒", "0.8"}},
		{{"480p", 2.64, "豆 / 秒", "2.64"}, {"480p · 生成与参考视频总时长", 1.54, "豆 / 秒", "1.54"}, {"1080p", 7.92, "豆 / 秒", "7.92"}},
		{{"480p", 1, "豆 / 秒", "1"}, {"480p · 含参考视频", 1, "豆 / 秒", "1"}},
		{{"1k", 1, "豆 / 次", "1"}, {"2k", 2, "豆 / 次", "2"}},
	}
	if err != nil || len(r.Items) != len(want) || !r.Items[0].VideoRequired {
		t.Fatalf("unexpected items: %v %v", r.Items, err)
	}
	for i, item := range r.Items {
		if !slices.Equal(item.Prices, want[i]) {
			t.Fatalf("%s: got %+v, want %+v", item.ID, item.Prices, want[i])
		}
	}
}

func TestStarcreateInvalidResponse(t *testing.T) {
	for _, s := range []string{"null", "<html>login</html>", `{"error":"busy"}`} {
		if _, err := parseStarcreate([]byte(s), nil); err == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
}

func TestStarcreateOpenCatalogIsNotRuntimeHealth(t *testing.T) {
	empty, err := parseStarcreate([]byte("[]"), nil)
	if err != nil || empty.Items == nil || len(empty.Items) != 0 {
		t.Fatal("valid empty catalog lost")
	}
	r, err := parseStarcreate([]byte(`[{"model":"SEEDANCE_26_V3"}]`), nil)
	if err != nil || len(r.Items) != 1 || r.Items[0].CatalogAvailable == nil || !*r.Items[0].CatalogAvailable || r.Items[0].Status != "unknown" {
		t.Fatal("catalog listing is not health")
	}
}
