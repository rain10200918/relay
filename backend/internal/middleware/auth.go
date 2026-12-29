package middleware

import (
	"crypto/hmac"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"relay/internal/web"
)

const CustomerCookie = "relay_client"
const AdminCookie = "relay_ops"

// LabBearer is restricted to the isolated benchmark and test receivers.
// Historical automatic-login cookies are never accepted.
func LabBearer(key string) gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values("Authorization")
		if key == "" || len(values) != 1 || !hmac.Equal([]byte(values[0]), []byte("Bearer "+key)) {
			web.Fail(c, 401, "unauthorized", "请使用有效的访问密钥")
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

// Both the gateway and the destination validate the request. Browser origins
// can be the stable public address or the process's own local preview.
func Local(addrs ...string) gin.HandlerFunc {
	hosts := make(map[string]bool)
	for _, addr := range addrs {
		host, port, err := net.SplitHostPort(addr)
		if err == nil && host == "127.0.0.1" && port != "" {
			hosts[addr] = true
			hosts["localhost:"+port] = true
		}
	}
	valid := func(host string) bool { return hosts[host] }
	return func(c *gin.Context) {
		src := c.GetHeader("Origin")
		if !valid(c.Request.Host) || (src != "" && (!strings.HasPrefix(src, "http://") || !valid(strings.TrimPrefix(src, "http://")))) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("X-Frame-Options", "DENY")
		c.Next()
	}
}
