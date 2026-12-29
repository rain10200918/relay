package pokoodata

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPublicDataCannotPublishRoutes(t *testing.T) {
	dir := t.TempDir()
	f, err := decode(snapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	approved := map[string]string{"KOKO-seedance-2.6": "pokoo-seedance-2.6"}
	f.UpdatedAt = f.UpdatedAt.Add(time.Minute)
	for _, x := range f.Items {
		x["approved"] = true
		x["platform"] = "injected"
	}
	file := filepath.Join(dir, "pokoo-public.json")
	write := func() {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(source string) {
		b, err := Availability(dir, approved)
		if err != nil {
			t.Fatal(err)
		}
		var data feed
		if err := json.Unmarshal(b, &data); err != nil || data.Source != source {
			t.Fatal(err, data.Source)
		}
		enabled := 0
		for _, x := range data.Items {
			code := approved[x["id"].(string)]
			if x["approved"] != (code != "") || x["platform"] != code {
				t.Fatal("public route leaked")
			}
			if code != "" {
				enabled++
			}
		}
		if enabled != 1 {
			t.Fatal("bad count")
		}
	}
	read("snapshot")
	write()
	read("public")
	f.Items[0]["id"] = "unknown"
	write()
	read("snapshot")
	f.Items[0]["category"] = "image"
	write()
	read("snapshot")
}
