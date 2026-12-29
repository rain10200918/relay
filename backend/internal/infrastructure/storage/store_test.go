package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func localOnly(t *testing.T) {
	t.Helper()
	for _, key := range []string{"S3_ENDPOINT", "S3_BUCKET", "S3_PREFIX", "S3_ACCESS_KEY", "S3_SECRET_KEY", "SNAP_STORAGE_FILE"} {
		t.Setenv(key, "")
	}
}

func TestStorageFailsClosed(t *testing.T) {
	localOnly(t)
	root := t.TempDir()
	path := filepath.Join(root, "snap.yaml")
	if err := os.WriteFile(path, []byte("STORAGE_LOCAL_ENDPOINT: ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SNAP_STORAGE_FILE", path)
	if _, err := New(root); err == nil {
		t.Fatal("missing configured endpoint must not silently redirect writes")
	}
	t.Setenv("SNAP_STORAGE_FILE", "")
	t.Setenv("S3_PREFIX", "../../snap")
	if _, err := New(root); err == nil {
		t.Fatal("accepted unsafe S3 prefix")
	}
}

func TestLocalStorageBoundaries(t *testing.T) {
	localOnly(t)
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if store.Endpoint() != "file://local" || store.Bucket() != "local" || store.Driver() != "本地私有存储" {
		t.Fatal("wrong local store")
	}
	ctx := context.Background()
	if _, err = store.Open(ctx, "../../private"); err == nil {
		t.Fatal("non-UUID key allowed")
	}
	for _, size := range []int64{5, 7} {
		if _, err = store.Put(ctx, bytes.NewReader([]byte("invalid")), "image", size); err == nil {
			t.Fatal("invalid payload accepted")
		}
	}
}

func TestPrivateFileRoundtrip(t *testing.T) {
	localOnly(t)
	for _, cmd := range []string{"ffprobe", "ffmpeg"} {
		if _, err := exec.LookPath(cmd); err != nil {
			t.Skip("media tools not installed")
		}
	}
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, test := range []struct {
		path, kind, mime string
		duration         int64
	}{
		{"3.jpg", "image", "image/jpeg", 0},
		{"mock.mp4", "video", "video/mp4", 5000},
	} {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", test.path))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = store.Put(ctx, bytes.NewReader(data), "audio", 0); err == nil {
			t.Fatal("accepted mismatched stream type")
		}
		meta, err := store.Put(ctx, bytes.NewReader(data), test.kind, int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if meta.MIME != test.mime || meta.Duration != test.duration || meta.SHA != fmt.Sprintf("%x", sha256.Sum256(data)) || meta.Size != int64(len(data)) {
			t.Fatalf("metadata mismatch %+v", meta)
		}
		f, err := store.Open(ctx, meta.Key)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := io.ReadAll(f)
		f.Close()
		if err != nil || !bytes.Equal(saved, data) {
			t.Fatalf("readback mismatch for %s", test.path)
		}
	}
}

func TestDeliveryKeyAndReadbackOnRetry(t *testing.T) {
	localOnly(t)
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := store.PutDelivery(ctx, nil, "video", "", false); err == nil {
		t.Fatal("empty attempt must not use a random output key")
	}
	for _, cmd := range []string{"ffprobe", "ffmpeg"} {
		if _, err := exec.LookPath(cmd); err != nil {
			t.Skip("media tools not installed")
		}
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "mock.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	attempt := uuid.New()
	first, err := store.PutDelivery(ctx, bytes.NewReader(data), "video", attempt.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	if first.Key != uuid.NewHash(sha256.New(), attempt, digest[:], 8).String() {
		t.Fatalf("unexpected delivery key %q", first.Key)
	}
	retry := func() error {
		m, err := store.PutDelivery(ctx, bytes.NewReader(data), "video", attempt.String(), true)
		if m != first {
			t.Fatalf("retry metadata changed: %+v", m)
		}
		return err
	}
	if err := retry(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(store.local); err != nil || len(entries) != 1 {
		t.Fatalf("duplicate delivery object: %v, %v", entries, err)
	}
	other, err := store.PutDelivery(ctx, bytes.NewReader(data), "video", uuid.NewString(), true)
	if err != nil || other.Key == first.Key {
		t.Fatal("distinct attempts must not share an object", err)
	}
	upload, err := store.Put(ctx, bytes.NewReader(data), "video", 0)
	if err != nil || uuid.MustParse(upload.Key).Version() != 4 {
		t.Fatal("ordinary upload must still use a random UUID", err)
	}
	// Existing data with the wrong digest or size must never be overwritten.
	path := filepath.Join(store.local, first.Key)
	for _, invalid := range [][]byte{make([]byte, len(data)), data[:len(data)-1]} {
		if err := os.WriteFile(path, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if err := retry(); err == nil {
			t.Fatal("reused an unverified object")
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, invalid) {
			t.Fatal("overwrote existing bytes", err)
		}
	}
}

func TestInspectionCPUBudget(t *testing.T) {
	for cores, want := range map[int]int{1: 1, 2: 1, 4: 1, 6: 2, 8: 3, 12: 4, 16: 4, 32: 4} {
		if n := inspectionSlots(cores); n != want {
			t.Errorf("%d CPUs: got %d slots, want %d", cores, n, want)
		}
	}
}
