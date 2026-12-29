// Package api exposes the customer order API. File operations are wired
// separately so the billing endpoints never accept unverified media bytes.
package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"relay/internal/domain/identity"
	"relay/internal/domain/pricing"
	"relay/internal/dto"
	"relay/internal/middleware"
	"relay/internal/service/order"
	"relay/internal/web"
)

type Handler struct{ orders *order.Service }

func New(s *order.Service) *Handler { return &Handler{orders: s} }

func (h *Handler) Register(v *gin.RouterGroup) {
	v.GET("/models", h.models)
	v.POST("/quotes", h.quote)
	v.POST("/videos", h.submit(pricing.Video))
	v.POST("/images/generations", h.submit(pricing.Image))
	v.GET("/tasks", h.tasks)
	v.GET("/tasks/:id", h.tasks)
	v.GET("/videos/:id", h.tasks)
	v.GET("/videos/:id/content", h.tasks)
	v.POST("/tasks/:id/cancel", h.cancel)
	v.GET("/balance", h.balance)
	v.GET("/usage", h.usage)
}

func orderError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, pricing.ErrInvalid):
		web.Fail(c, 422, "invalid_request", "请检查幂等键、提示词、线路和参考素材")
	case errors.Is(err, pricing.ErrSpec):
		web.Fail(c, 422, "unsupported_spec", "当前模型不支持此分辨率、画幅、时长或数量")
	case errors.Is(err, pricing.ErrReference):
		web.Fail(c, 422, "unsupported_reference", "请核对参考素材的用途和数量")
	case errors.Is(err, pricing.ErrUnavailable):
		web.Fail(c, 503, "route_unavailable", "当前规格暂停接收新任务")
	case errors.Is(err, pricing.ErrFile):
		web.Fail(c, 422, "file_unavailable", "素材未就绪、已过期，或参考视频超过 15 秒")
	default:
		web.Error(c, err)
	}
}

func (h *Handler) models(c *gin.Context) {
	rows, err := h.orders.Models(c.Request.Context())
	if err != nil {
		web.Error(c, err)
		return
	}
	web.Respond(c, rows, "")
}

func (h *Handler) quote(c *gin.Context) {
	var in dto.Input
	if !web.Decode(c, &in) {
		return
	}
	q, err := h.orders.Quote(c.Request.Context(), in)
	if err != nil {
		orderError(c, err)
		return
	}
	c.JSON(http.StatusOK, q)
}

func (h *Handler) submit(operation string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in dto.Input
		if !web.Decode(c, &in) {
			return
		}
		id, err := h.orders.Submit(c.Request.Context(), c.GetHeader("Idempotency-Key"), operation, in)
		if err != nil {
			orderError(c, err)
			return
		}
		c.Header("Location", "/v1/tasks/"+id)
		h.taskResponse(c, id, http.StatusAccepted)
	}
}

func (h *Handler) cancel(c *gin.Context) {
	id := c.Param("id")
	if uuid.Validate(id) != nil {
		c.Status(404)
		return
	}
	if err := h.orders.Cancel(c.Request.Context(), id); err != nil {
		web.Error(c, err)
		return
	}
	h.taskResponse(c, id, http.StatusAccepted)
}

func (h *Handler) tasks(c *gin.Context) {
	id := c.Param("id")
	if id != "" && uuid.Validate(id) != nil {
		c.Status(404)
		return
	}
	h.taskResponse(c, id, http.StatusOK)
}

func (h *Handler) taskResponse(c *gin.Context, id string, status int) {
	rows, err := h.orders.Tasks(c.Request.Context(), id)
	if err != nil {
		web.Error(c, err)
		return
	}
	if id == "" {
		web.Respond(c, rows, "")
		return
	}
	if len(rows) == 0 {
		c.Status(404)
		return
	}
	row := rows[0]
	switch c.FullPath() {
	case "/v1/videos/:id", "/v1/videos/:id/content":
		if row["operation"] != pricing.Video {
			c.Status(404)
			return
		}
		if c.FullPath() == "/v1/videos/:id/content" {
			outputs, _ := row["outputs"].([]any)
			if len(outputs) == 0 {
				web.Fail(c, 409, "not_ready", "暂无可下载结果")
				return
			}
			target := outputs[0].(map[string]any)["url"].(string)
			c.Redirect(http.StatusFound, target)
			return
		}
	}
	c.Header("Retry-After", "2")
	c.JSON(status, row)
}

func (h *Handler) balance(c *gin.Context) {
	row, err := h.orders.Balance(c.Request.Context())
	if err != nil {
		web.Error(c, err)
		return
	}
	c.JSON(http.StatusOK, row)
}

func (h *Handler) usage(c *gin.Context) {
	after, err := strconv.ParseUint(c.DefaultQuery("after_seq", "0"), 10, 63)
	if err != nil {
		web.Fail(c, 400, "invalid_cursor", "after_seq 必须为非负整数")
		return
	}
	rows, err := h.orders.Usage(c.Request.Context(), int64(after))
	if err != nil {
		web.Error(c, err)
		return
	}
	web.Respond(c, rows, "")
}

// RegisterPortal binds tenant-specific readers after authentication. The
// simulator-only submission and pricing paths are never mounted here.
func RegisterPortal(g *gin.RouterGroup, orders func(identity.Principal) *order.Service) {
	bind := func(fn func(*Handler, *gin.Context)) gin.HandlerFunc {
		return func(c *gin.Context) { fn(New(orders(middleware.Current(c))), c) }
	}
	g.GET("/tasks", bind((*Handler).tasks))
	g.GET("/tasks/:id", bind((*Handler).tasks))
	g.GET("/videos/:id", bind((*Handler).tasks))
	g.GET("/videos/:id/content", bind((*Handler).tasks))
	g.POST("/tasks/:id/cancel", bind((*Handler).cancel))
	g.GET("/balance", bind((*Handler).balance))
	g.GET("/usage", bind((*Handler).usage))
	for _, path := range []string{"/videos", "/images/generations", "/quotes"} {
		g.POST(path, func(c *gin.Context) {
			web.Fail(c, 403, "generation_disabled", "暂未开放生成，不会提交任务或扣费")
		})
	}
}
