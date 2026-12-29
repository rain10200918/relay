package admin

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"relay/internal/middleware"
	"relay/internal/service/customercatalog"
)

// The admin process owns account observations. Only a whitelisted, aggregated
// projection is available on the customer route. Never forward control data.
func RegisterCustomerCatalog(r *gin.Engine, key string, svc *customercatalog.Service) {
	RegisterCatalogWithAuth(r, middleware.LabBearer(key), svc)
}
func RegisterCatalogWithAuth(r *gin.Engine, auth gin.HandlerFunc, svc *customercatalog.Service) {
	read := func(c *gin.Context) {
		report := svc.Read(c.Request.Context())
		c.JSON(http.StatusOK, report)
	}
	r.GET("/v1/catalog", auth, read)
	r.GET("/v1/models", auth, read)
}
