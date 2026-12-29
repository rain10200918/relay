package admin

import (
	"github.com/gin-gonic/gin"

	"relay/internal/domain/pricing"
	"relay/internal/service/customercatalog"
	"relay/internal/web"
)

type publishPrices struct {
	Model   string `json:"model"`
	Version *int64 `json:"version"`
	Rates   []struct {
		Resolution string `json:"resolution"`
		Billing    string `json:"billing"`
		UnitMU     *int64 `json:"unit_mu"`
	} `json:"rates"`
}

func RegisterPricing(g *gin.RouterGroup, svc *customercatalog.Service) {
	g.GET("/pricing", func(c *gin.Context) {
		models, err := svc.Pricing(c.Request.Context())
		if err != nil {
			web.Error(c, err)
			return
		}
		c.JSON(200, gin.H{"models": models})
	})
	g.POST("/pricing", func(c *gin.Context) {
		var q publishPrices
		if !web.Decode(c, &q) {
			return
		}
		if q.Version == nil || q.Rates == nil {
			web.Fail(c, 400, "invalid_price_list", "请提供售价版本和完整规则列表。")
			return
		}
		rates := make([]pricing.Rate, 0, len(q.Rates))
		for _, p := range q.Rates {
			if p.UnitMU == nil {
				web.Fail(c, 400, "missing_price", "单价不能为空，免费请明确填写 0。")
				return
			}
			rates = append(rates, pricing.Rate{Resolution: p.Resolution, Billing: p.Billing, UnitMU: *p.UnitMU})
		}
		m, err := svc.Publish(c.Request.Context(), q.Model, *q.Version, rates)
		if err != nil {
			web.Error(c, err)
			return
		}
		c.JSON(200, m)
	})
}
