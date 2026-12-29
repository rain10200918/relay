package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	boot "relay/internal/bootstrap/access"
	"relay/internal/config"
	"relay/internal/domain/identity"
	"relay/internal/handler/access"
	"relay/internal/handler/api"
	"relay/internal/middleware"
	repo "relay/internal/repository/order"
	"relay/internal/router"
	"relay/internal/service/order"
	"relay/internal/signing"
	"relay/tools/adminsql"
)

func portalAPI(ports config.Topology, pool *pgxpool.Pool) *gin.Engine {
	s := boot.New(pool)
	signer := signing.New(ports.Origin(), []byte(uuid.NewString()))
	r := router.APIWithAuth(ports, middleware.Customer(s), "test", func(g *gin.RouterGroup) {
		api.RegisterPortal(g, func(p identity.Principal) *order.Service {
			return order.New(repo.New(pool, p.TenantID, p.KeyID), signer.ForTenant(p.TenantID).Link)
		})
	})
	router.ForwardModels(r, ports)
	access.RegisterCustomer(r, s)
	return r
}

// Only used with the disposable database returned by priceTestDB.
func insertTestAdmin(t *testing.T, pool *pgxpool.Pool, name, email, password string) string {
	t.Helper()
	statement, code, err := adminsql.Prepare(t.Context(), name, email, password)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(statement, password) || strings.Contains(statement, code) {
		t.Fatal("plaintext in admin SQL")
	}
	if _, err = pool.Exec(t.Context(), statement); err != nil {
		t.Fatal(err)
	}
	return code
}

func TestPortalPostgres(t *testing.T) {
	pool := priceTestDB(t).DB
	ctx := t.Context()
	svc := boot.New(pool)
	ports := config.Topology{API: config.API, Admin: config.Admin}
	ops := router.AdminWithAuth(ports, middleware.Admin(svc), "test", func(g *gin.RouterGroup) { g.GET("/private", func(c *gin.Context) { c.Status(204) }) })
	access.RegisterAdmin(ops, svc)
	api := portalAPI(ports, pool)
	type obj = map[string]any
	type actor struct{ cookie, key string }
	var nobody actor
	call := func(a actor, path string, body obj) *httptest.ResponseRecorder {
		method := "GET"
		if body != nil {
			method = "POST"
		}
		data, _ := json.Marshal(body)
		req := httptest.NewRequest(method, ports.Origin()+path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tenant-Id", uuid.NewString())
		req.Header.Set("X-Relay-Role", "admin")
		req.AddCookie(&http.Cookie{Name: "relay_client", Value: "legacy"})
		req.AddCookie(&http.Cookie{Name: "relay_ops", Value: "legacy"})
		if a.key != "" {
			req.Header.Set("Authorization", "Bearer "+a.key)
		}
		h, cookie := api, "relay_customer_session"
		if strings.HasPrefix(path, "/control/") || path == "/admin/" {
			h, cookie = ops, "relay_admin_session"
		}
		if a.cookie != "" {
			req.AddCookie(&http.Cookie{Name: cookie, Value: a.cookie})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	check := func(a actor, path string, body obj, want int) obj {
		t.Helper()
		out := call(a, path, body)
		if out.Code != want {
			t.Fatalf("%s returned %d, expected %d", path, out.Code, want)
		}
		var result obj
		if out.Body.Len() > 0 {
			if e := json.Unmarshal(out.Body.Bytes(), &result); e != nil {
				t.Fatal(e)
			}
		}
		if cookies := out.Result().Cookies(); len(cookies) > 0 && cookies[0].MaxAge > 0 {
			if !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path == "/" {
				t.Fatal("session cookie flags")
			}
			result["cookie"] = cookies[0].Value
		}
		return result
	}
	for _, p := range []string{"/", "/admin/"} {
		if call(nobody, p, nil).Header().Get("Set-Cookie") != "" {
			t.Fatal("implicit login")
		}
	}
	for _, p := range []string{"/v1/tasks", "/v1/auth/me", "/v1/keys", "/control/private", "/control/users"} {
		check(nobody, p, nil, 401)
	}
	// A fresh installation has no setup route, account or pre-authenticated cookie.
	check(nobody, "/control/auth/me", nil, 401)
	check(nobody, "/control/auth/status", nil, 404)
	check(nobody, "/control/auth/setup", obj{}, 404)
	check(nobody, "/control/auth/register", obj{}, 404)
	check(nobody, "/v1/auth/register", obj{"name": "test", "email": "manager@example.org", "password": uuid.NewString(), "role": "admin"}, 400)
	check(nobody, "/v1/auth/register", obj{"name": "test", "email": "manager@example.org", "password": uuid.NewString(), "token": "legacy"}, 400)
	adminEmail, adminPassword := "manager@example.org", uuid.NewString()
	auth := obj{"email": adminEmail, "password": adminPassword}
	check(nobody, "/control/auth/login", auth, 401)
	var count int
	if err := pool.QueryRow(ctx, "select count(*) from portal_users").Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected provisioned user", count, err)
	}
	insertTestAdmin(t, pool, "管理", "MANAGER@example.org", adminPassword)
	admin := actor{cookie: check(nobody, "/control/auth/login", auth, 200)["cookie"].(string)}
	check(admin, "/control/private", nil, 204)
	check(admin, "/v1/auth/me", nil, 401)
	check(admin, "/control/auth/setup", obj{}, 404)
	second := uuid.NewString()
	const name = `O'Brien \ 总监`
	code := insertTestAdmin(t, pool, name, "second@example.org", second)
	secondAuth := obj{"email": "second@example.org", "password": second}
	if check(nobody, "/control/auth/login", secondAuth, 200)["user"].(obj)["name"] != name {
		t.Fatal("manual admin name mismatch")
	}
	check(nobody, "/control/auth/reset", obj{"email": "second@example.org", "password": uuid.NewString(), "recovery_code": code}, 200)
	check(nobody, "/control/auth/login", secondAuth, 401)
	check(admin, "/control/private", nil, 204)
	pw := uuid.NewString()
	registration := obj{"name": "第一位", "email": "A@example.org", "password": pw}
	a := check(nobody, "/v1/auth/register", registration, 200)
	alice := actor{cookie: a["cookie"].(string)}
	aliceID := a["user"].(obj)["id"].(string)
	registration["email"] = "a@example.org"
	check(nobody, "/v1/auth/register", registration, 409)
	b := check(nobody, "/v1/auth/register", obj{"name": "另一位", "email": "b@example.org", "password": pw}, 200)
	bob := actor{cookie: b["cookie"].(string)}
	if a["user"].(obj)["tenant_id"] == b["user"].(obj)["tenant_id"] {
		t.Fatal("tenant shared")
	}
	check(alice, "/control/private", nil, 401)
	check(alice, "/v1/auth/profile", obj{"name": "新名字"}, 200)
	if check(admin, "/control/users?q=新名字", nil, 200)["total"] != float64(1) {
		t.Fatal("user search failed")
	}
	userURL := "/control/users/" + aliceID
	in := obj{"request_id": uuid.NewString(), "delta_mu": 5000000, "reason": "核对入账"}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if call(admin, userURL+"/adjust", in).Code != 200 {
				t.Error("adjust retry")
			}
		})
	}
	wg.Wait()
	in["delta_mu"] = -1
	check(admin, userURL+"/adjust", in, 409)
	in["request_id"] = uuid.NewString()
	in["delta_mu"] = -6000000
	check(admin, userURL+"/adjust", in, 409)
	in["delta_mu"] = -1000000
	check(admin, userURL+"/adjust", in, 200)
	if check(alice, "/v1/balance", nil, 200)["available_mu"] != float64(4000000) || check(bob, "/v1/balance", nil, 200)["available_mu"] != float64(0) {
		t.Fatal("wallet isolation")
	}
	if len(check(alice, "/v1/usage", nil, 200)["data"].([]any)) != 2 || len(check(bob, "/v1/usage", nil, 200)["data"].([]any)) != 0 {
		t.Fatal("ledger isolation")
	}
	check(alice, "/v1/keys", obj{"name": "no", "scopes": []string{"admin"}}, 400)
	keyIn := obj{"name": "client", "daily_limit": 1, "limit_mu": 1000000, "scopes": []string{"billing"}}
	created := check(alice, "/v1/keys", keyIn, 200)
	key := actor{key: created["secret"].(string)}
	id := created["key"].(obj)["id"].(string)
	url := "/v1/keys/" + id
	check(bob, url+"/revoke", obj{}, 404)
	check(bob, url+"/update", keyIn, 404)
	check(admin, "/control/users/"+b["user"].(obj)["id"].(string)+"/keys/"+id+"/revoke", obj{}, 404)
	check(key, "/control/private", nil, 401)
	check(actor{alice.cookie, key.key}, "/v1/keys", nil, 401)
	check(key, "/v1/tasks", nil, 403)
	results := make(chan int, 12)
	for range cap(results) {
		wg.Go(func() { results <- call(key, "/v1/balance", nil).Code })
	}
	wg.Wait()
	close(results)
	ok := 0
	for v := range results {
		if v == 200 {
			ok++
		} else if v != 429 {
			t.Fatal("incorrect key quota status", v)
		}
	}
	if ok != 1 {
		t.Fatal("daily budget overspent", ok)
	}
	for _, raw := range []*httptest.ResponseRecorder{call(alice, "/v1/keys", nil), call(admin, userURL, nil)} {
		if raw.Code != 200 || strings.Contains(raw.Body.String(), key.key) || !strings.Contains(raw.Body.String(), `"today_requests":1`) {
			t.Fatal("secret leak or wrong usage")
		}
	}
	keyIn["enabled"] = false
	keyIn["daily_limit"] = 0
	check(alice, url+"/update", keyIn, 200)
	check(key, "/v1/balance", nil, 401)
	keyIn["enabled"] = true
	check(alice, url+"/update", keyIn, 200)
	check(key, "/v1/balance", nil, 200)
	check(admin, userURL+"/update", obj{"enabled": false, "max_outstanding": 3}, 200)
	check(key, "/v1/balance", nil, 401)
	check(alice, "/v1/auth/me", nil, 401)
	check(admin, userURL+"/update", obj{"enabled": true, "max_outstanding": 5}, 200)
	check(alice, "/v1/auth/me", nil, 401)
	login := obj{"email": "a@example.org", "password": pw}
	alice.cookie = check(nobody, "/v1/auth/login", login, 200)["cookie"].(string)
	check(admin, userURL+"/keys/"+id+"/revoke", obj{}, 200)
	check(key, "/v1/balance", nil, 401)
	check(alice, url+"/update", keyIn, 404)
	fresh := check(alice, "/v1/keys", keyIn, 200)
	other := actor{key: fresh["secret"].(string)}
	for _, p := range []string{"/v1/videos", "/v1/images/generations", "/v1/quotes"} {
		check(alice, p, obj{}, 403)
	}
	reset := obj{"email": "a@example.org", "password": uuid.NewString(), "recovery_code": a["recovery_code"]}
	check(nobody, "/v1/auth/reset", reset, 200)
	check(nobody, "/v1/auth/reset", reset, 400)
	check(alice, "/v1/auth/me", nil, 401)
	check(other, "/v1/balance", nil, 401)
	check(nobody, "/v1/auth/login", login, 401)
	login["password"] = reset["password"]
	alice.cookie = check(nobody, "/v1/auth/login", login, 200)["cookie"].(string)
	check(alice, "/v1/auth/password", obj{"current_password": login["password"], "password": uuid.NewString()}, 200)
	check(alice, "/v1/auth/me", nil, 401)
	check(bob, "/v1/auth/logout", obj{}, 200)
	check(bob, "/v1/auth/me", nil, 401)
	var n int
	if e := pool.QueryRow(ctx, "select count(*) from tasks").Scan(&n); e != nil || n != 0 {
		t.Fatal("unexpected jobs", n, e)
	}
	t.Logf("Verified two tenants, %d simultaneous key requests and six concurrent adjustment retries", cap(results))
}

// Verify the monetary guard in the database directly. There is no dispatcher,
// AMQP publisher, API submission or provider in this temporary database.
func TestPortalReservationsPostgres(t *testing.T) {
	pool := priceTestDB(t).DB
	ctx := t.Context()
	s := boot.New(pool)
	register := func(name string) identity.Principal {
		r, e := s.RegisterCustomer(ctx, name, name+"@example.org", uuid.NewString())
		if e != nil {
			t.Fatal(e)
		}
		p, e := s.Authenticate(ctx, "customer", r.Session, "", "")
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	a, b := register("alice"), register("bob")
	spec := identity.KeySpec{Name: "quota", Scopes: []string{"tasks"}, Limit: 2500000}
	key, secret, e := s.Save(ctx, a, "", spec)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Exec(ctx, `select credit_wallet($1,'private-ledger-check',10000000)`, a.TenantID); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	jobs := make(chan string, 2)
	for range 2 {
		wg.Go(func() {
			var id string
			err := pool.QueryRow(ctx, `select admit_local($1,$2,$3,m.id,'video',
    '{"prompt":"ledger","duration":5,"resolution":"720p"}',2500000)::text from models m where m.code='seedance-2.6'`,
				a.TenantID, key.ID, uuid.NewString()).Scan(&id)
			if err == nil {
				jobs <- id
			} else if !strings.Contains(err.Error(), "key budget exceeded") {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(jobs)
	if len(jobs) != 1 {
		t.Fatalf("wanted a single hold, got %d", len(jobs))
	}
	id := <-jobs
	r := portalAPI(config.Topology{API: config.API, Admin: config.Admin}, pool)
	_, otherToken, e := s.Save(ctx, b, "", spec)
	if e != nil {
		t.Fatal(e)
	}
	for _, method := range []string{"GET", "POST"} {
		path := "/v1/tasks/" + id
		if method == "POST" {
			path += "/cancel"
		}
		req := httptest.NewRequest(method, "http://"+config.API+path, nil)
		req.Header.Set("X-Tenant-ID", a.TenantID)
		req.Header.Set("Authorization", "Bearer "+otherToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 404 {
			t.Fatal("cross-tenant request", method, w.Code)
		}
	}
	req := httptest.NewRequest("GET", "http://"+config.API+"/v1/tasks/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), id) {
		t.Fatal("owner cannot read task", w.Code)
	}
	if _, e = pool.Exec(ctx, `update api_keys set expires_at=now()-interval '1 second' where id=$1`, key.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Authenticate(ctx, "customer", "", "Bearer "+secret, "tasks"); e == nil {
		t.Fatal("expired key accepted")
	}
}
