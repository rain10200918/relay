// Package media serves the authenticated file API and capability-based
// object endpoints. Objects are streamed and support HEAD and ranged GET.
package media

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"relay/internal/domain/media"
	"relay/internal/service/asset"
	"relay/internal/web"
)

type Handler struct{ service *asset.Service }

func New(s *asset.Service) *Handler { return &Handler{service: s} }

func (h *Handler) Register(v *gin.RouterGroup, r *gin.Engine) {
	v.POST("/files", h.registerFile)
	v.GET("/files", h.files)
	v.GET("/files/:id", h.files)
	v.POST("/files/:id/complete", h.files)
	r.PUT("/objects/:id", h.object)
	r.GET("/objects/:id", h.object)
	r.HEAD("/objects/:id", h.object)
}

func (h *Handler) registerFile(c *gin.Context) {
	var form media.FileForm
	if !web.Decode(c, &form) {
		return
	}
	grant, err := h.service.Register(c.Request.Context(), c.GetHeader("Idempotency-Key"), form)
	if err != nil {
		web.Error(c, err)
		return
	}
	c.JSON(http.StatusCreated, grant)
}

func (h *Handler) files(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")
	if id != "" && uuid.Validate(id) != nil {
		c.Status(http.StatusNotFound)
		return
	}
	if c.Request.Method == http.MethodPost {
		if err := h.service.Complete(ctx, id); err != nil {
			web.Error(c, err)
			return
		}
	}
	rows, err := h.service.Files(ctx, id)
	if err != nil {
		web.Error(c, err)
		return
	}
	web.Respond(c, rows, id)
}

func (h *Handler) object(c *gin.Context) {
	id := c.Param("id")
	if !h.service.Verify(c.Request.Method, id, c.Query("expires"), c.Query("sig")) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodPut {
		if err := h.service.Upload(ctx, id, c.Request.Body); err != nil {
			web.Error(c, err)
			return
		}
		c.Status(http.StatusOK)
		return
	}
	stream, m, err := h.service.Open(ctx, id)
	if errors.Is(err, media.ErrUnavailable) {
		c.Status(http.StatusNotFound)
		return
	}
	if err != nil {
		web.Error(c, err)
		return
	}
	defer stream.Close()
	c.Header("Content-Type", m.MIME)
	c.Header("X-Duration-Ms", strconv.FormatInt(m.Duration, 10))
	c.Header("Cache-Control", "private, no-store")
	http.ServeContent(c.Writer, c.Request, id, time.Time{}, stream)
}
