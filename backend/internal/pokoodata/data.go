// Package pokoodata keeps public observations separate from the three
// explicitly reviewed, synthetic purchase contracts.
package pokoodata

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed catalog.json
var Catalog []byte

//go:embed availability.json
var snapshot []byte

// LocalKey identifies only the built-in loopback fixture. Multi-site labs
// assign separate high-entropy test keys and private ports.
func LocalKey() string { return strings.Repeat("0", 64) }

type feed struct {
	UpdatedAt time.Time        `json:"updatedAt"`
	Window    int              `json:"windowMinutes"`
	Bucket    int              `json:"bucketMinutes"`
	Items     []map[string]any `json:"items"`
	Source    string           `json:"source"`
}

func decode(raw []byte, allow map[string]string) (feed, error) {
	var f feed
	bad := errors.New("invalid Pokoo video feed")
	if len(raw) > 2000000 || json.Unmarshal(raw, &f) != nil || len(f.Items) == 0 || f.UpdatedAt.IsZero() ||
		f.Window < 1 || f.Bucket <= 0 || f.Window > 1440 || f.Window%f.Bucket != 0 {
		return f, bad
	}
	seen := map[string]bool{}
	for _, x := range f.Items {
		id, _ := x["id"].(string)
		group, _ := x["groupTag"].(string)
		buckets, ok := x["buckets"].([]any)
		if id == "" || seen[id] || x["category"] != "video" || !ok || len(buckets) != f.Window/f.Bucket ||
			(group != "HappyWan" && group != "Seedance 2.5" && group != "Seedance 2.6") ||
			(allow != nil && allow[id] != group) {
			return f, bad
		}
		seen[id] = true
	}
	return f, nil
}

// Availability exposes only the three selected families. No public field
// grants a purchase route. Approval is always derived from the local DB.
func Availability(root string, approved map[string]string) ([]byte, error) {
	f, err := decode(snapshot, nil)
	if err != nil {
		return nil, err
	}
	f.Source = "snapshot"
	allow := map[string]string{}
	for _, item := range f.Items {
		allow[item["id"].(string)] = item["groupTag"].(string)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "pokoo-public.json")); err == nil {
		if current, err := decode(raw, allow); err == nil && !current.UpdatedAt.Before(f.UpdatedAt) {
			f = current
			f.Source = "public"
		}
	}
	for _, item := range f.Items {
		product := approved[item["id"].(string)]
		item["approved"] = product != ""
		item["platform"] = product
	}
	return json.Marshal(f)
}
