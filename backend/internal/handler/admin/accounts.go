package admin

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"relay/internal/service/channelkeys"
	"relay/internal/web"
)

// RegisterAccounts is mounted only in the authenticated local admin group.
// The only representation returned for a credential is a masked Account.
func RegisterAccounts(g *gin.RouterGroup, svc *channelkeys.Service) {
	accounts := g.Group("/accounts", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if svc == nil {
			web.Fail(c, 503, "vault_unavailable", "密钥库不可用，请检查本机主密钥、文件权限和管理服务实例")
			return
		}
		if c.Request.URL.RawQuery != "" {
			web.Fail(c, 400, "no_query", "此接口不接受 URL 参数")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		c.Next()
	})
	respond := func(c *gin.Context, err error) {
		if err != nil {
			web.Error(c, err)
			return
		}
		c.JSON(200, gin.H{"accounts": svc.List()})
	}
	accounts.GET("", func(c *gin.Context) { respond(c, nil) })
	decode := func(c *gin.Context, dst any) bool {
		if c.ContentType() != "application/json" {
			web.Fail(c, 415, "json_required", "请通过 JSON 请求体提交凭据")
			return false
		}
		return web.Decode(c, dst)
	}
	accounts.POST("", func(c *gin.Context) {
		var in struct{ Provider, Name, Key string }
		if decode(c, &in) {
			respond(c, svc.Add(in.Provider, in.Name, in.Key))
		}
	})
	accounts.POST("/:id/rotate", func(c *gin.Context) {
		var in struct{ Key string }
		if decode(c, &in) {
			respond(c, svc.Rotate(c.Param("id"), in.Key))
		}
	})
	accounts.POST("/:id/sync", func(c *gin.Context) { respond(c, svc.Sync(c.Param("id"))) })
	accounts.POST("/:id/remove", func(c *gin.Context) { respond(c, svc.Remove(c.Param("id"))) })
}
