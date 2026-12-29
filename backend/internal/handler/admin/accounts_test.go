package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"relay/internal/config"
	"relay/internal/provider/accountread"
	keys "relay/internal/repository/channelkeys"
	"relay/internal/router"
	"relay/internal/service/channelkeys"
)

type offlineReader struct{ calls chan string }

func (o offlineReader) Read(_ context.Context, p, k string) accountread.Snapshot {
	o.calls <- p
	return accountread.Snapshot{Authenticated: true, Balance: &accountread.Balance{Amount: "0", Unit: "豆"}}
}

func TestAdminChannelCRUD(t *testing.T) {
	vault, err := keys.Open(t.TempDir(), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	reader := offlineReader{calls: make(chan string, 4)}
	svc, err := channelkeys.New(vault, reader)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	ports, err := config.LocalTopology()
	if err != nil {
		t.Fatal(err)
	}
	host := router.Admin(ports, "operator", "test", func(g *gin.RouterGroup) { RegisterAccounts(g, svc) })
	call := func(path, body, token string, want int) []channelkeys.Account {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "http://"+ports.Admin+"/control/accounts"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", ports.Origin())
		w := httptest.NewRecorder()
		host.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), "offline-key") {
			t.Fatalf("status or redaction failure %d, expected %d", w.Code, want)
		}
		if want != 200 {
			return nil
		}
		var payload struct{ Accounts []channelkeys.Account }
		if w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &payload) != nil || payload.Accounts == nil {
			t.Fatal("invalid admin account response")
		}
		return payload.Accounts
	}
	call("", "", "customer", 401)
	call("?key=offline-key-1234", "", "operator", 400)
	call("", `{"provider":"pokoo","name":"a","key":"offline-key-1234","url":"https://example.invalid"}`, "operator", 400)
	added := call("", `{"provider":"starcreate","name":"alias","key":"offline-key-1234"}`, "operator", 200)
	if len(added) != 1 || !strings.HasSuffix(added[0].Mask, "1234") {
		t.Fatal("unexpected key representation")
	}
	path := "/" + added[0].ID
	waitForRead := func() {
		t.Helper()
		select {
		case p := <-reader.calls:
			if p != "starcreate" {
				t.Fatal("wrong provider")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("automatic sync not started")
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			got := call("", "", "operator", 200)[0]
			if !got.Syncing && got.Authenticated && got.Balance != nil && got.Balance.Amount == "0" {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("result not published")
	}
	waitForRead()
	rotated := call(path+"/rotate", `{"key":"offline-key-7890"}`, "operator", 200)
	if len(rotated) != 1 || !strings.HasSuffix(rotated[0].Mask, "7890") {
		t.Fatal("rotate failed")
	}
	waitForRead()
	if len(call(path+"/remove", "{}", "operator", 200)) != 0 {
		t.Fatal("not removed")
	}
	call(path+"/sync", "{}", "operator", 404)
	rows, err := vault.Load()
	if err != nil || len(rows) != 0 {
		t.Fatal("deleted key retained")
	}
}
