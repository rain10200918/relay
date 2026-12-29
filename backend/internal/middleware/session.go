package middleware

import (
	"github.com/gin-gonic/gin"
	"strings"

	"relay/internal/domain/identity"
	"relay/internal/service/access"
	"relay/internal/web"
)

const principalKey = "relay.principal"

func SessionCookie(role string) string {
	if role == identity.Admin {
		return "relay_admin_session"
	}
	return "relay_customer_session"
}
func Current(c *gin.Context) identity.Principal {
	return c.MustGet(principalKey).(identity.Principal)
}

func scope(path string) string {
	switch {
	case path == "/v1/models" || path == "/v1/catalog":
		return "catalog"
	case path == "/v1/files" || strings.HasPrefix(path, "/v1/files/"):
		return "files"
	case path == "/v1/balance" || path == "/v1/usage":
		return "billing"
	case path == "/v1/tasks" || strings.HasPrefix(path, "/v1/tasks/") || path == "/v1/videos" || strings.HasPrefix(path, "/v1/videos/") || path == "/v1/images/generations" || path == "/v1/quotes":
		return "tasks"
	}
	// Unlisted routes (notably auth and keys) require a browser session.
	return ""
}
func Customer(s *access.Service) gin.HandlerFunc { return protect(s, identity.Customer) }
func Admin(s *access.Service) gin.HandlerFunc    { return protect(s, identity.Admin) }
func protect(s *access.Service, role string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		token, _ := c.Cookie(SessionCookie(role))
		if values := c.Request.Header.Values("Authorization"); len(values) > 1 || len(values) == 1 && values[0] == "" {
			web.Fail(c, 401, "unauthorized", "请使用单一有效的访问凭据")
			return
		}
		p, e := s.Authenticate(c.Request.Context(), role, token, c.GetHeader("Authorization"), scope(c.FullPath()))
		if e != nil {
			web.Error(c, e)
			return
		}
		c.Set(principalKey, p)
		c.Next()
	}
}
