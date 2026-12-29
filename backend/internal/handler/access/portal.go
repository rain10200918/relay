// Package access serves the two independently authenticated portals.
package access

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"relay/internal/domain/identity"
	"relay/internal/middleware"
	"relay/internal/service/access"
	"relay/internal/web"
)

type Handler struct {
	svc        *access.Service
	role, path string
}

func RegisterCustomer(r *gin.Engine, s *access.Service) {
	h := Handler{s, identity.Customer, "/v1"}
	r.POST("/v1/auth/register", jsonOnly, h.signup)
	group := h.common(r, middleware.Customer(s))
	group.POST("/auth/profile", h.profile)
	group.GET("/keys", h.keys)
	group.POST("/keys", h.save)
	group.POST("/keys/:key_id/update", h.save)
	group.POST("/keys/:key_id/revoke", h.revoke)
}
func RegisterAdmin(r *gin.Engine, s *access.Service) {
	h := Handler{s, identity.Admin, "/control"}
	group := h.common(r, middleware.Admin(s))
	group.GET("/users", h.users)
	group.GET("/users/:id", h.detail)
	group.POST("/users/:id/update", h.update)
	group.POST("/users/:id/adjust", h.adjust)
	group.POST("/users/:id/keys/:key_id/revoke", h.revoke)
}
func jsonOnly(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.Request.Method == "POST" && c.ContentType() != "application/json" {
		web.Fail(c, 415, "json_required", "请使用 JSON 请求")
		return
	}
	c.Next()
}
func (h Handler) common(r *gin.Engine, guard gin.HandlerFunc) *gin.RouterGroup {
	group := r.Group(h.path, jsonOnly)
	public := group.Group("/auth")
	public.POST("/login", h.login)
	public.POST("/reset", h.reset)
	private := group.Group("", guard)
	private.GET("/auth/me", h.me)
	private.POST("/auth/logout", h.logout)
	private.POST("/auth/password", h.password)
	return private
}
func respond(c *gin.Context, out any, e error) {
	if e != nil {
		web.Error(c, e)
		return
	}
	c.JSON(http.StatusOK, out)
}
func (h Handler) cookie(c *gin.Context, value string) {
	age := 86400
	if value == "" {
		age = -1
	}
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(middleware.SessionCookie(h.role), value, age, h.path, "", c.Request.TLS != nil, true)
}
func (h Handler) limit(c *gin.Context, max int) bool {
	if e := h.svc.Allow(c.Request.Context(), c.FullPath()+"/"+c.ClientIP(), max); e != nil {
		web.Error(c, e)
		return false
	}
	return true
}
func (h Handler) signup(c *gin.Context) {
	var in struct{ Name, Email, Password string }
	if !web.Decode(c, &in) || !h.limit(c, 30) {
		return
	}
	r, e := h.svc.RegisterCustomer(c.Request.Context(), in.Name, in.Email, in.Password)
	if e == nil {
		h.cookie(c, r.Session)
	}
	respond(c, r, e)
}
func (h Handler) login(c *gin.Context) {
	var in struct{ Email, Password string }
	if !web.Decode(c, &in) || !h.limit(c, 120) {
		return
	}
	r, e := h.svc.Login(c.Request.Context(), h.role, in.Email, in.Password)
	if e == nil {
		h.cookie(c, r.Session)
	}
	respond(c, r, e)
}
func (h Handler) me(c *gin.Context) {
	u, e := h.svc.Me(c.Request.Context(), middleware.Current(c))
	respond(c, gin.H{"user": u}, e)
}
func (h Handler) logout(c *gin.Context) {
	e := h.svc.Logout(c.Request.Context(), middleware.Current(c))
	if e == nil {
		h.cookie(c, "")
	}
	respond(c, gin.H{"ok": true}, e)
}
func (h Handler) reset(c *gin.Context) {
	var in struct {
		Email, Password string
		Recovery        string `json:"recovery_code"`
	}
	if !web.Decode(c, &in) || !h.limit(c, 40) {
		return
	}
	code, e := h.svc.Password(c.Request.Context(), identity.Principal{Role: h.role}, in.Email, in.Recovery, in.Password)
	if e == nil {
		h.cookie(c, "")
	}
	respond(c, gin.H{"recovery_code": code}, e)
}
func (h Handler) password(c *gin.Context) {
	var in struct {
		Password string
		Current  string `json:"current_password"`
	}
	if !web.Decode(c, &in) {
		return
	}
	code, e := h.svc.Password(c.Request.Context(), middleware.Current(c), "", in.Current, in.Password)
	if e == nil {
		h.cookie(c, "")
	}
	respond(c, gin.H{"recovery_code": code}, e)
}
func (h Handler) profile(c *gin.Context) {
	var in struct{ Name string }
	if !web.Decode(c, &in) {
		return
	}
	user, e := h.svc.Rename(c.Request.Context(), middleware.Current(c), in.Name)
	respond(c, gin.H{"user": user}, e)
}
func (h Handler) keys(c *gin.Context) {
	keys, e := h.svc.Keys(c.Request.Context(), middleware.Current(c))
	respond(c, gin.H{"data": keys}, e)
}
func (h Handler) save(c *gin.Context) {
	var in identity.KeySpec
	if !web.Decode(c, &in) {
		return
	}
	k, secret, e := h.svc.Save(c.Request.Context(), middleware.Current(c), c.Param("key_id"), in)
	out := gin.H{"key": k}
	if secret != "" {
		out["secret"] = secret
	}
	respond(c, out, e)
}
func (h Handler) revoke(c *gin.Context) {
	e := h.svc.Revoke(c.Request.Context(), middleware.Current(c), c.Param("id"), c.Param("key_id"))
	respond(c, gin.H{"ok": true}, e)
}
func (h Handler) users(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	rows, n, e := h.svc.Users(c.Request.Context(), middleware.Current(c), c.Query("q"), page)
	respond(c, gin.H{"data": rows, "total": n}, e)
}
func (h Handler) detail(c *gin.Context) {
	d, e := h.svc.Detail(c.Request.Context(), middleware.Current(c), c.Param("id"))
	respond(c, d, e)
}
func (h Handler) update(c *gin.Context) {
	var in identity.Policy
	if !web.Decode(c, &in) {
		return
	}
	u, e := h.svc.Update(c.Request.Context(), middleware.Current(c), c.Param("id"), in)
	respond(c, gin.H{"user": u}, e)
}
func (h Handler) adjust(c *gin.Context) {
	var in identity.Adjustment
	if !web.Decode(c, &in) {
		return
	}
	u, e := h.svc.Adjust(c.Request.Context(), middleware.Current(c), c.Param("id"), in)
	respond(c, gin.H{"user": u}, e)
}
