// Command caps3 provisions and verifies one fresh test-only bucket. No bucket
// listing, credentials, application object names or signed URLs are logged.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"go.yaml.in/yaml/v3"
	"relay/internal/infrastructure/storage"
)

const base = ".run/cp/next/work/"
const marker = ".relay-load-owner"

type workspace struct{ Bucket, Nonce string }

func require(ok bool) {
	if !ok {
		panic("invalid test workspace or ownership")
	}
}
func check(err error) {
	if err == nil {
		return
	}
	r := minio.ToErrorResponse(err)
	var ue *url.Error
	if errors.As(err, &ue) {
		fmt.Fprintf(os.Stderr, "private endpoint unavailable (%T)\n", ue.Err)
	} else {
		fmt.Fprintf(os.Stderr, "S3 test failed: http=%d code=%q (%T)\n", r.StatusCode, r.Code, err)
	}
	os.Exit(1)
}
func token() string {
	var b [12]byte
	_, e := rand.Read(b[:])
	check(e)
	return hex.EncodeToString(b[:])
}
func main() {
	require(len(os.Args) >= 2)
	raw, err := os.ReadFile(os.Getenv("SNAP_STORAGE_FILE"))
	check(err)
	cfg := map[string]string{}
	check(yaml.Unmarshal(raw, &cfg))
	u, err := url.Parse(cfg["STORAGE_LOCAL_ENDPOINT"])
	check(err)
	require(u.Host == "127.0.0.1:58443" && u.Scheme == "https" && u.Host != "" && u.User == nil && strings.Trim(u.Path, "/") == "" && u.RawQuery == "")
	c, err := minio.New(u.Host, &minio.Options{Secure: true, Region: os.Getenv("S3_REGION"), BucketLookup: minio.BucketLookupPath, Creds: credentials.NewStaticV4(cfg["STORAGE_LOCAL_ACCESS_KEY"], cfg["STORAGE_LOCAL_SECRET_KEY"], "")})
	check(err)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	state := base + "local-bucket.json"
	var w workspace
	if os.Args[1] == "create" {
		w = workspace{Bucket: "relay-load-" + token(), Nonce: token()}
		fd, e := os.OpenFile(state, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		check(e)
		check(json.NewEncoder(fd).Encode(w))
		check(fd.Close())
		check(c.MakeBucket(ctx, w.Bucket, minio.MakeBucketOptions{Region: os.Getenv("S3_REGION")}))
		_, e = c.PutObject(ctx, w.Bucket, marker, strings.NewReader(w.Nonce), int64(len(w.Nonce)), minio.PutObjectOptions{})
		check(e)
	}
	b, e := os.ReadFile(state)
	check(e)
	check(json.Unmarshal(b, &w))
	require(regexp.MustCompile("^relay-load-[a-f0-9]{24}$").MatchString(w.Bucket) && len(w.Nonce) == 24)
	obj, e := c.GetObject(ctx, w.Bucket, marker, minio.GetObjectOptions{})
	check(e)
	v, e := io.ReadAll(io.LimitReader(obj, 128))
	check(e)
	check(obj.Close())
	require(string(v) == w.Nonce)
	if os.Args[1] == "create" || os.Args[1] == "check" {
		fmt.Println("owned private test workspace verified")
		return
	}
	file, e := os.ReadFile(base + "720p.mp4")
	check(e)
	h := sha256.Sum256(file)
	switch os.Args[1] {
	case "retry":
		prefix := "relay-next-proof-" + token()[:12]
		for _, k := range []string{"S3_ENDPOINT", "S3_ACCESS_KEY", "S3_SECRET_KEY"} {
			check(os.Unsetenv(k))
		}
		check(os.Setenv("S3_BUCKET", w.Bucket))
		check(os.Setenv("S3_PREFIX", prefix))
		store, e := storage.New(base)
		check(e)
		require(store.Bucket() == w.Bucket && store.Endpoint() == "https://127.0.0.1:58443")
		first, second := uuid.NewString(), uuid.NewString()
		a, e := store.PutDelivery(ctx, bytes.NewReader(file), "video", first, false)
		check(e)
		meta, e := c.StatObject(ctx, w.Bucket, prefix+"/v1/"+a.Key, minio.StatObjectOptions{})
		check(e)
		b, e := store.PutDelivery(ctx, bytes.NewReader(file), "video", first, true)
		check(e)
		again, e := c.StatObject(ctx, w.Bucket, prefix+"/v1/"+b.Key, minio.StatObjectOptions{})
		check(e)
		require(a == b && a.SHA == hex.EncodeToString(h[:]) && a.Size == int64(len(file)) && meta.LastModified.Equal(again.LastModified))
		third, e := store.PutDelivery(ctx, bytes.NewReader(file), "video", second, true)
		check(e)
		require(a.Key != third.Key && a.SHA == third.SHA && third.Size == a.Size)
		count := 0
		for item := range c.ListObjects(ctx, w.Bucket, minio.ListObjectsOptions{Prefix: prefix + "/v1/", Recursive: true}) {
			check(item.Err)
			require(item.Size == a.Size)
			count++
		}
		check(ctx.Err())
		require(count == 2)
		check(json.NewEncoder(os.Stdout).Encode(map[string]any{"calls": 3, "objects": count, "attempts": 2, "stable_key": a.Key == b.Key, "stable_modified": meta.LastModified.Equal(again.LastModified), "sha256": a.SHA, "bytes": a.Size}))
	case "probe":
		path := "relay-probe/" + token() + ".mp4"
		begin := time.Now()
		meta, e := c.PutObject(ctx, w.Bucket, path, bytes.NewReader(file), int64(len(file)), minio.PutObjectOptions{ContentType: "video/mp4", DisableMultipart: true})
		check(e)
		written := time.Now()
		stream, e := c.GetObject(ctx, w.Bucket, path, minio.GetObjectOptions{})
		check(e)
		sha := sha256.New()
		n, e := io.Copy(sha, io.LimitReader(stream, int64(len(file)+1)))
		check(e)
		check(stream.Close())
		end := time.Now()
		require(meta.Size == n && n == int64(len(file)) && bytes.Equal(sha.Sum(nil), h[:]))
		check(json.NewEncoder(os.Stdout).Encode(map[string]any{"bytes": n, "sha256": hex.EncodeToString(h[:]), "put_ms": written.Sub(begin).Milliseconds(), "get_ms": end.Sub(written).Milliseconds()}))
	case "reap":
		// Only already delivered copies of the synthetic file from this loopback lab.
		require(len(os.Args) == 3 && regexp.MustCompile("^relay-next-[a-z0-9-]{2,30}$").MatchString(os.Args[2]))
		prefix := os.Args[2] + "/v1/"
		match := regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")
		var ids []string
		check(json.NewDecoder(io.LimitReader(os.Stdin, 32768)).Decode(&ids))
		require(len(ids) > 0 && len(ids) <= 500)
		for _, id := range ids {
			require(match.MatchString(id))
		}
		for _, id := range ids {
			key := prefix + id
			meta, err := c.StatObject(ctx, w.Bucket, key, minio.StatObjectOptions{})
			check(err)
			require(meta.Size == int64(len(file)))
			check(c.RemoveObject(ctx, w.Bucket, key, minio.RemoveObjectOptions{}))
			fmt.Println(id)
		}
	case "list":
		require(len(os.Args) == 3 && regexp.MustCompile("^relay-next-[a-z0-9-]{2,30}$").MatchString(os.Args[2]))
		prefix := os.Args[2] + "/v1/"
		match := regexp.MustCompile("^[a-f0-9-]{36}$")
		enc := json.NewEncoder(os.Stdout)
		for item := range c.ListObjects(ctx, w.Bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
			check(item.Err)
			id := strings.TrimPrefix(item.Key, prefix)
			require(match.MatchString(id))
			check(enc.Encode(map[string]any{"id": id, "size": item.Size}))
		}
		check(ctx.Err())
	default:
		panic("unrecognized test action")
	}
}
