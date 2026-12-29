package admin

import (
	"github.com/gin-gonic/gin"
	"relay/internal/domain/billing"
	"relay/internal/service/availability"
	"relay/internal/service/control"
	"relay/internal/web"
)

type Handler struct {
	svc       *control.Service
	summaries batch
}

func New(s *control.Service) *Handler { return &Handler{svc: s} }
func (h *Handler) Register(g *gin.RouterGroup, feeds availability.Source) {
	registerAvailability(g, feeds)
	g.GET("/overview", h.overview)
	g.POST("/quote", h.preview)
	g.POST("/channel", h.channel)
	g.POST("/sync", h.syncNow)
	g.POST("/reconcile", h.reconcile)
}
func (h *Handler) overview(c *gin.Context) {
	report, err := h.summaries.read(c.Request.Context(), h.svc.Overview)
	if err != nil {
		web.Error(c, err)
		return
	}
	c.Data(200, "application/json; charset=utf-8", report)
}
func (h *Handler) preview(c *gin.Context) {
	var q struct {
		Platform string  `json:"platform"`
		Duration int     `json:"duration"`
		Video    []int64 `json:"video_ms"`
	}
	if !web.Decode(c, &q) {
		return
	}
	rows, err := h.svc.Preview(c.Request.Context(), q.Platform, q.Duration, q.Video)
	if err != nil {
		web.Error(c, err)
		return
	}
	web.Respond(c, rows, "")
}
func (h *Handler) channel(c *gin.Context) {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if !web.Decode(c, &in) {
		return
	}
	if in.Enabled == nil {
		web.Fail(c, 422, "missing_enabled", "请选择是否启用渠道")
		return
	}
	if err := h.svc.SetEnabled(c.Request.Context(), *in.Enabled); err != nil {
		web.Error(c, err)
		return
	}
	msg := "已暂停渠道新单，在途任务继续查单"
	if *in.Enabled {
		msg = "已启用渠道，审核有效的线路可接收新单"
	}
	c.JSON(200, gin.H{"message": msg})
}
func (h *Handler) syncNow(c *gin.Context) {
	if err := h.svc.SyncCatalog(c.Request.Context()); err != nil {
		web.Fail(c, 502, "catalog", "目录同步失败，保留上一次快照")
		return
	}
	c.JSON(200, gin.H{"message": "已核对模拟渠道目录与价格版本"})
}
func (h *Handler) reconcile(c *gin.Context) {
	var bill billing.Statement
	if !web.Decode(c, &bill) {
		return
	}
	if err := h.svc.Reconcile(c.Request.Context(), bill); err != nil {
		web.Error(c, err)
		return
	}
	c.JSON(200, gin.H{"message": "已按原币累计扣款和退款核对采购账单"})
}
