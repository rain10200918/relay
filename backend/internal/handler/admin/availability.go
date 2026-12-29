package admin

import (
	"github.com/gin-gonic/gin"

	"relay/internal/service/availability"
	"relay/internal/web"
)

func registerAvailability(g *gin.RouterGroup, feeds availability.Source) {
	g.GET("/availability/:provider", func(c *gin.Context) {
		report, err := availability.Read(c.Request.Context(), feeds, c.Param("provider"))
		if err != nil {
			web.Error(c, err)
			return
		}
		c.JSON(200, report)
	})
}
