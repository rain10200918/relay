package starcreate

import (
	"bytes"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func startPersistent(t *testing.T, dir string) (*Client, func()) {
	t.Helper()
	h, err := PersistentMock([]byte(catalogFixture), []byte("video-sample-bytes"), []byte("image-sample-bytes"), dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+api, "mock-key", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	return c, srv.Close
}

func TestPersistentRestart(t *testing.T) {
	for _, tc := range []struct {
		flag  string
		image bool
	}{
		{"[429]", false}, {"[202]", true},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			ctx := t.Context()
			dir := filepath.Join(t.TempDir(), "state")
			c, stop := startPersistent(t, dir)
			prompt := "private prompt " + tc.flag
			media, model, count := "video", "SEEDANCE_26_V3", 1
			body := wireVideo(t, prompt)
			if tc.image {
				media, model, count = "image", "mj-v8.2", 4
				var err error
				body, err = Build(media, model, requestID, prompt, "base", "1:1", 0, nil, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			created, err := c.Submit(ctx, media, body)
			if err != nil || created.ID == "" {
				t.Fatal(created, err)
			}
			if tc.flag == "[429]" {
				res, err := c.Poll(ctx, media, created.ID)
				if err != nil || res.Status != "throttled" {
					t.Fatal(res, err)
				}
			} else if created.Status != "unknown" {
				t.Fatal(created)
			}
			stop()
			data, err := os.ReadFile(filepath.Join(dir, created.ID+".json"))
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{prompt, "mock-key", requestID, "sample-bytes", "client_request_id", "sig="} {
				if bytes.Contains(data, []byte(secret)) {
					t.Fatal("saved sensitive field")
				}
			}
			c, stop = startPersistent(t, dir)
			repeated, err := c.Submit(ctx, media, body)
			if err != nil || repeated.ID != created.ID {
				t.Fatal(repeated, err)
			}
			change, err := c.Submit(ctx, media, bytes.Replace(body, []byte("private"), []byte("new"), 1))
			if err != nil || change.Code != "CONFLICT" {
				t.Fatal(change, err)
			}
			running, err := c.PollFor(ctx, media, created.ID, model, count)
			if err != nil || running.Status != "running" {
				t.Fatal(running, err)
			}
			stop()
			c, stop = startPersistent(t, dir)
			done, err := c.PollFor(ctx, media, created.ID, model, count)
			if err != nil || done.Status != "succeeded" || len(done.URLs) != count || done.Beans != created.Beans {
				t.Fatal(done, err)
			}
			stop()
			c, stop = startPersistent(t, dir)
			for _, link := range done.URLs {
				rc, err := c.Download(ctx, link)
				if err != nil {
					t.Fatal(err)
				}
				data, err = io.ReadAll(rc)
				rc.Close()
				if err != nil || string(data) != media+"-sample-bytes" {
					t.Fatal("artifact mismatch", err)
				}
			}
			stop()
			// A different fixture must not silently replace an old artifact.
			if _, err = PersistentMock([]byte(catalogFixture), []byte("changed"), []byte("changed"), dir); err == nil {
				t.Fatal("replaced artifact")
			}
			if err = os.WriteFile(filepath.Join(dir, created.ID+".json"), []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = PersistentMock([]byte(catalogFixture), []byte("video-sample-bytes"), []byte("image-sample-bytes"), dir); err == nil {
				t.Fatal("silently lost idempotency state")
			}
		})
	}
}

func TestPersistentWriteFailure(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	c, stop := startPersistent(t, dir)
	created, err := c.Submit(ctx, "video", wireVideo(t, "private"))
	if err != nil || created.Status != "accepted" {
		t.Fatal(created, err)
	}
	running, err := c.Poll(ctx, "video", created.ID)
	if err != nil || running.Status != "running" {
		t.Fatal(running, err)
	}
	if err = os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := c.Poll(ctx, "video", created.ID)
		if err != nil || out.Status != "unknown" || out.URL != "" || out.Beans != "" {
			t.Fatal(out, err)
		}
	}
	if _, err = c.Download(ctx, api+"/mock-content/"+created.ID+"/0"); err == nil {
		t.Fatal("undurable success was downloadable")
	}
	stop()
	if err = os.Rename(dir+".moved", dir); err != nil {
		t.Fatal(err)
	}
	c, stop = startPersistent(t, dir)
	out, err := c.PollFor(ctx, "video", created.ID, "SEEDANCE_26_V3", 1)
	if err != nil || out.Status != "succeeded" {
		t.Fatal(out, err)
	}
	stop()
}

func TestPersistentLostReceipt(t *testing.T) {
	dir := t.TempDir()
	c, stop := startPersistent(t, dir)
	body := wireVideo(t, "[timeout]")
	out, err := c.Submit(t.Context(), "video", body)
	if err == nil || out.ID != "" || out.Status != "unknown" {
		t.Fatal(out, err)
	}
	stop()
	c, stop = startPersistent(t, dir)
	// Only an explicit test of provider idempotency. The worker never re-POSTs.
	changed, err := c.Submit(t.Context(), "video", wireVideo(t, "changed"))
	if err != nil || changed.Code != "CONFLICT" {
		t.Fatal(changed, err)
	}
	existing, err := c.Submit(t.Context(), "video", body)
	if err != nil || existing.Status != "accepted" || existing.ID == "" {
		t.Fatal(existing, err)
	}
	stop()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("duplicate task", err)
	}
}

func TestPersistentSubmitFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	c, stop := startPersistent(t, dir)
	if err := os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	body := wireVideo(t, "private")
	for i := range 2 {
		if i == 1 {
			if err := os.Rename(dir+".moved", dir); err != nil {
				t.Fatal(err)
			}
		}
		out, err := c.Submit(t.Context(), "video", body)
		if err != nil || out.Status != "unknown" || out.ID != "" || out.Code != "HTTP_503" {
			t.Fatal(out, err)
		}
	}
	stop()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("write retried after storage failure", err)
	}
}

func TestPersistentTerminalFailure(t *testing.T) {
	for _, tc := range []struct{ prompt, status string }{{"[fail]", "failed"}, {"[refund]", "refunded"}} {
		t.Run(tc.status, func(t *testing.T) {
			dir := t.TempDir()
			c, stop := startPersistent(t, dir)
			out, err := c.Submit(t.Context(), "video", wireVideo(t, tc.prompt))
			if err != nil || out.ID == "" {
				t.Fatal(out, err)
			}
			for _, status := range []string{"running", tc.status} {
				res, err := c.Poll(t.Context(), "video", out.ID)
				if err != nil || res.Status != status {
					t.Fatal(res, err)
				}
			}
			stop()
			c, stop = startPersistent(t, dir)
			res, err := c.PollFor(t.Context(), "video", out.ID, "SEEDANCE_26_V3", 1)
			if err != nil || res.Status != tc.status || res.URL != "" {
				t.Fatal(res, err)
			}
			if _, err = c.Download(t.Context(), api+"/mock-content/"+out.ID+"/0"); err == nil {
				t.Fatal("failed artifact became downloadable")
			}
			stop()
		})
	}
}
