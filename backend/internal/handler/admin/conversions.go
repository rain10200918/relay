package admin

import (
	"context"

	"github.com/gin-gonic/gin"

	"relay/internal/domain/pricing"
	"relay/internal/web"
)

type conversionStore interface {
	LoadConversions(context.Context) (pricing.Conversions, error)
	SaveConversions(context.Context, pricing.Conversions) (pricing.Conversions, error)
}

func RegisterConversions(g *gin.RouterGroup, store conversionStore) {
	g.GET("/pricing/conversions", func(c *gin.Context) {
		current, err := store.LoadConversions(c.Request.Context())
		if err != nil {
			web.Error(c, err)
			return
		}
		c.JSON(200, current)
	})
	g.POST("/pricing/conversions", func(c *gin.Context) {
		var q struct {
			Version *int64  `json:"version"`
			Bean    *string `json:"bean"`
			Point   *string `json:"point"`
		}
		if !web.Decode(c, &q) {
			return
		}
		if q.Version == nil || q.Bean == nil || q.Point == nil {
			web.Fail(c, 400, "missing_conversions", "请提供换算版本、每元豆数和每元积分数。未设置的项请传空字符串。")
			return
		}
		next := pricing.Conversions{Version: *q.Version, Bean: *q.Bean, Point: *q.Point}
		if err := next.Validate(); err != nil {
			web.Error(c, err)
			return
		}
		saved, err := store.SaveConversions(c.Request.Context(), next)
		if err != nil {
			web.Error(c, err)
			return
		}
		c.JSON(200, saved)
	})
}
