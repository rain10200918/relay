package scheduling

import (
	"reflect"
	"testing"
	"time"

	"relay/internal/dto"
	"relay/internal/provider"
)

func TestPlanFreezesOrderedReferencesAndWireIdentity(t *testing.T) {
	now := time.Unix(1000, 0)
	route := Route{Media: "video", Model: "UPSTREAM", Input: dto.Input{
		Model: "local", Prompt: "sun", Duration: 15, Ratio: "16:9", Resolution: "720p",
		Refs: []dto.Reference{
			{ID: "b", Type: "image", Role: "reference_image"},
			{ID: "c", Type: "video", Role: "reference_video"},
			{ID: "a", Type: "image", Role: "reference_image"},
			{ID: "d", Type: "audio", Role: "reference_audio"},
		},
	}}
	signed := 0
	var got provider.Request
	plan, err := PreparePlan(route, now, func(method, id string, until time.Time) string {
		if method != "GET" || until.Sub(now) != 3*time.Hour {
			t.Fatal("invalid signing window")
		}
		signed++
		return "/signed/" + id
	}, func(req provider.Request) ([]byte, error) {
		got = req
		return []byte(req.RequestID), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	original := `["UPSTREAM",{"model":"local","prompt":"sun","duration":15,"aspect_ratio":"16:9","resolution":"720p","references":[{"file_id":"b","type":"image","role":"reference_image"},{"file_id":"c","type":"video","role":"reference_video"},{"file_id":"a","type":"image","role":"reference_image"},{"file_id":"d","type":"audio","role":"reference_audio"}]},{"audio":["/signed/d"],"image":["/signed/b","/signed/a"],"video":["/signed/c"]}]`
	if plan.Digest != Digest([]byte(original)) || plan.Until.Sub(now) != 3*time.Hour {
		t.Fatal("incompatible template digest or expiry")
	}
	route.Input.Refs[0].ID = "changed"
	body, err := plan.Render("request-1")
	want := provider.Request{Media: "video", Model: "UPSTREAM", RequestID: "request-1", Prompt: "sun", Resolution: "720p", Duration: 15, Aspect: "16:9",
		Images: []string{"/signed/b", "/signed/a"}, Videos: []string{"/signed/c"}, Audios: []string{"/signed/d"}}
	if err != nil || string(body) != "request-1" || signed != 4 || !reflect.DeepEqual(want, got) {
		t.Fatalf("unexpected build: %#v, signed %d, err %v", got, signed, err)
	}
}
