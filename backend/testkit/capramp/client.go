package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"time"

	"github.com/google/uuid"
)

type api struct {
	http    *http.Client
	targets []string
	tenants []tenant
}

func makeClient(o options, targets []string, tenants []tenant) *api {
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: o.workers, MaxIdleConns: o.workers, IdleConnTimeout: 30 * time.Second, DisableCompression: true},
		Timeout: o.timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &api{client, targets, tenants}
}
func (a *api) preflight(ctx context.Context) error {
	for _, target := range a.targets {
		req, err := http.NewRequestWithContext(ctx, "GET", target+"/healthz", nil)
		if err != nil {
			return err
		}
		r, err := a.http.Do(req)
		if err != nil {
			return err
		}
		var health struct{ Service, Mode, Status string }
		err = json.NewDecoder(io.LimitReader(r.Body, 65536)).Decode(&health)
		r.Body.Close()
		if err != nil || r.StatusCode != 200 || health.Mode != "mock" || health.Status != "ok" || health.Service != "api" {
			return fmt.Errorf("requires a healthy local mock API on %s", target)
		}
	}
	return nil
}

type request struct {
	op                 string
	seq, target, index int
	owner              task
	input              fixture
	due                time.Duration
}
type result struct {
	request
	start, end time.Duration
	code       int
	failure    string
	row        struct {
		ID, Status string
		Error      struct{ Code string }
	}
}

var errorCode = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)

func (a *api) call(ctx context.Context, job request, origin time.Time) (r result) {
	return a.callAt(ctx, job, origin, time.Since(origin))
}

func (a *api) callAt(ctx context.Context, job request, origin time.Time, started time.Duration) (r result) {
	r.request = job
	r.start = started
	defer func() { r.end = time.Since(origin) }()
	method, path, want := "GET", "/v1/tasks/"+job.owner.ID, http.StatusOK
	var data []byte
	switch job.op {
	case "create":
		method, path, want = "POST", "/v1/videos", http.StatusAccepted
		data = job.input.body()
	case "cancel":
		method, path, want = "POST", path+"/cancel", http.StatusAccepted
		data = []byte("{}")
	}
	req, err := http.NewRequestWithContext(ctx, method, a.targets[job.target]+path, nil)
	if err != nil {
		r.failure = "request"
		return
	}
	if job.op == "create" {
		req.Header.Set("Idempotency-Key", job.owner.Idem)
	}
	if data != nil {
		// Do not set GetBody. A lost POST response must be counted and reconciled.
		req.Body = io.NopCloser(bytes.NewReader(data))
		req.ContentLength = int64(len(data))
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+a.tenants[job.owner.Tenant].Key)
	resp, err := a.http.Do(req)
	if err != nil {
		var ne net.Error
		r.failure = "transport"
		if errors.As(err, &ne) && ne.Timeout() {
			r.failure = "timeout"
		}
		return
	}
	defer resp.Body.Close()
	r.code = resp.StatusCode
	b, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(b) > 1<<20 {
		r.failure = "invalid_body"
		return
	}
	err = json.Unmarshal(b, &r.row)
	if r.code != want {
		r.failure = "http"
		if errorCode.MatchString(r.row.Error.Code) {
			r.failure = r.row.Error.Code
		}
		return
	}
	if err != nil || uuid.Validate(r.row.ID) != nil {
		r.failure = "invalid_reply"
		return
	}
	if job.op != "create" && r.row.ID != job.owner.ID {
		r.failure = "wrong_task"
		return
	}
	switch r.row.Status {
	case "queued", "processing", "confirming", "transferring", "succeeded", "failed", "canceled":
	default:
		r.failure = "invalid_state"
	}
	return
}
