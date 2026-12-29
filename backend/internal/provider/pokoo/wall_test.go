package pokoo

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"relay/internal/pokoodata"
)

// Only the test clock is virtual. Exercise real mock handlers and restart
// straight from disk between polls, including once after the ready time.
func TestWallTimeRestartAndRefund(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pokoo")
	synctest.Test(t, func(t *testing.T) {
		var server http.Handler
		restart := func() {
			var err error
			server, err = PersistentMock(pokoodata.Catalog, []byte("mp4"), dir, keyA)
			if err != nil {
				t.Fatal(err)
			}
		}
		call := func(path, prompt string, want int) *httptest.ResponseRecorder {
			t.Helper()
			method := "GET"
			var body []byte
			if prompt != "" {
				method = "POST"
				body, _ = json.Marshal(request{Model: "KOKO-seedance-2.6", Prompt: prompt, Ratio: "16:9", Resolution: "720P", Duration: 15})
			}
			r := httptest.NewRequest(method, path, bytes.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+keyA)
			w := httptest.NewRecorder()
			server.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("%s %s: got %d want %d", path, prompt, w.Code, want)
			}
			return w
		}
		submit := func(prompt string) string {
			var response struct{ ID string }
			if json.Unmarshal(call("/v1/videos", prompt, 200).Body.Bytes(), &response) != nil || response.ID == "" {
				t.Fatal("no ID")
			}
			return "/v1/videos/" + response.ID
		}
		status := func(path, want string) {
			t.Helper()
			var response struct{ Status string }
			if json.Unmarshal(call(path, "", 200).Body.Bytes(), &response) != nil || response.Status != want {
				t.Fatalf("%s: %s want %s", path, response.Status, want)
			}
		}
		balance := func(want string) {
			t.Helper()
			var b Balance
			if json.Unmarshal(call("/v1/balance", "", 200).Body.Bytes(), &b) != nil || b.Points.String() != want {
				t.Fatalf("balance %s want %s", b.Points, want)
			}
		}

		restart()
		for _, invalid := range []string{"[wall=29]", "[wall=601]", "[wall=abc]", "[wall=600"} {
			call("/v1/videos", invalid, 422)
		}
		balance("100000")
		start := time.Now().UnixMilli()
		good := submit("[wall=600][429]")
		bad := submit("[fail][wall=30]")
		if call(good, "", 429).Header().Get("Retry-After") != "2" {
			t.Fatal("retry delay lost")
		}
		time.Sleep(29*time.Second + 999*time.Millisecond)
		status(bad, "running")
		status(good, "running")
		call(good+"/content", "", 404)
		balance("99880")
		time.Sleep(time.Millisecond)
		restart()
		balance("99880")
		status(bad, "failed")
		balance("99940")
		time.Sleep(570*time.Second - time.Millisecond)
		status(good, "running")
		time.Sleep(time.Millisecond)
		restart()
		status(good, "completed")
		call(good+"/content", "", 200)
		status(bad, "failed")
		restart()
		balance("99940")
		var stats struct {
			Submits, Downloads int
			Tasks              []task
		}
		if json.Unmarshal(call("/mock-stats", "", 200).Body.Bytes(), &stats) != nil || stats.Submits != 2 || stats.Downloads != 1 || len(stats.Tasks) != 2 {
			t.Fatalf("stats %+v", stats)
		}
		for _, x := range stats.Tasks {
			want, polls := int64(600000), 4
			if x.Scenario == "fail" {
				want, polls = 30000, 3
			}
			if x.CreatedMS != start || x.ReadyMS-start != want || x.Polls != polls || len(x.Times) != polls || !x.validTiming() {
				t.Fatalf("%+v", x)
			}
		}
	})
}
