package web

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"relay/internal/fault"
)

func Fail(c *gin.Context, status int, code, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": msg}})
}
func Error(c *gin.Context, e error) {
	var pe *pgconn.PgError
	var f *fault.Error
	switch {
	case errors.As(e, &f):
		Fail(c, f.Status, f.Code, f.Message)
	case errors.Is(e, pgx.ErrNoRows):
		Fail(c, 404, "not_found", "未找到记录")
	case errors.Is(e, fault.Conflict) || strings.Contains(e.Error(), "idempotency conflict"):
		Fail(c, 409, "idempotency_conflict", "相同请求号的内容有变化，或操作已结束")
	case strings.Contains(e.Error(), "max charge"):
		Fail(c, 409, "quote_changed", "超出最高授权，请重新报价")
	case strings.Contains(e.Error(), "insufficient"):
		Fail(c, 402, "insufficient_balance", "可用余额不足")
	case strings.Contains(e.Error(), "backlog"):
		Fail(c, 429, "backlog_full", "待处理任务已满，请稍后再试")
	case errors.As(e, &pe) && (pe.Code == "P0001" || pe.Code == "23505" || pe.Code == "23514"):
		log.Print(fault.Safe(e))
		Fail(c, 409, "conflict", "请核对模型规格、文件状态或操作版本")
	default:
		log.Print(fault.Safe(e))
		Fail(c, 500, "internal", "服务暂不可用，请保留原请求号查询")
	}
}
func Decode(c *gin.Context, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		Fail(c, 400, "invalid_json", "请检查 JSON 字段、类型和长度")
		return false
	}
	return true
}
func Respond(c *gin.Context, rows []map[string]any, id string) {
	if id == "" {
		c.JSON(200, gin.H{"data": rows})
		return
	}
	if len(rows) == 0 {
		c.Status(404)
		return
	}
	c.JSON(200, rows[0])
}
