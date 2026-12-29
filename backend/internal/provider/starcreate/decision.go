package starcreate

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"relay/internal/provider"
)

type Result = provider.Result

// Retry-After is either nonnegative decimal seconds or an HTTP date.
// Round dates up and saturate only at the local duration representation.
func retrySeconds(value string, now time.Time) int {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	const limit = min(int64(math.MaxInt), int64(math.MaxInt64/time.Second))
	if value[0] >= '0' && value[0] <= '9' {
		var n int64
		for _, digit := range value {
			if digit < '0' || digit > '9' {
				return 0
			}
			n = min(limit, n*10+int64(digit-'0'))
		}
		return int(n)
	}
	until, err := http.ParseTime(value)
	if err != nil || !until.After(now) {
		return 0
	}
	// HTTP dates have whole-second precision, so this difference rounds up.
	return int(min(limit, until.Unix()-now.Unix()))
}

func str(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}

func (c *Client) decision(res response, want expectation, id string) Result {
	out := Result{Status: "unknown", ID: id}
	post := id == ""
	switch res.status {
	case 429:
		if !post {
			out.Status = "throttled"
		}
		out.RetryAfter = res.retryAfter
		out.Code = "RATE_LIMITED"
		return out
	case 401:
		out.Code = "UNAUTHORIZED"
		return out
	case 404:
		out.Code = "NOT_FOUND"
		return out
	case 409:
		out.Code = "CONFLICT"
		return out
	}
	var row map[string]json.RawMessage
	if !uniqueJSON(res.body) || json.Unmarshal(res.body, &row) != nil || row == nil {
		out.Code = "INVALID_RESPONSE"
		return out
	}
	if post && row["taskId"] == nil && row["status"] == nil {
		code := str(row["code"])
		if res.status == 400 && code == "INVALID_JSON" || res.status == 422 && code == "INVALID_PARAMETERS" ||
			res.status == 402 && (code == "INSUFFICIENT_BALANCE" || code == "KEY_QUOTA_EXCEEDED") {
			return Result{Status: "rejected", Code: code}
		}
	}
	if post && res.status != 201 && res.status != 202 || !post && res.status != 200 {
		out.Code = "HTTP_" + strconv.Itoa(res.status)
		return out
	}
	uid := str(row["taskId"])
	if !taskID.MatchString(uid) || !post && uid != id || str(row["model"]) != want.model {
		out.Code = "TASK_MISMATCH"
		return out
	}
	out.ID = uid
	if raw := row["priceBeans"]; raw != nil && string(raw) != "null" {
		out.Beans = decimal(raw)
		if out.Beans == "" {
			out.Code = "INVALID_PRICE"
			return out
		}
	}
	status := str(row["status"])
	if res.status == 202 || status == "RECONCILING" {
		out.Code = "RECONCILING"
		return out
	}
	switch status {
	case "PENDING":
		out.Status = "accepted"
	case "RUNNING":
		out.Status = "running"
	case "FAILED", "CANCELLED":
		out.Status = "failed"
		out.Code = status
	case "REFUNDED":
		out.Status = "refunded"
		out.Code = status
	case "SUCCEEDED":
		out.Status = "succeeded"
		if str(row["errorCode"]) == "OSS_VIDEO_RETENTION_EXPIRED" {
			out.Code = "DELIVERY_EXPIRED"
			return out
		}
		var links []string
		if want.media == "video" {
			links = []string{str(row["contentUrl"])}
		} else if json.Unmarshal(row["imageUrls"], &links) != nil {
			out.Code = "DELIVERY_INCOMPLETE"
			return out
		}
		if want.count < 1 || len(links) != want.count {
			out.Code = "DELIVERY_INCOMPLETE"
			return out
		}
		seen := make(map[string]bool)
		for _, link := range links {
			if link == "" || seen[link] {
				out.Code = "DELIVERY_INCOMPLETE"
				return out
			}
			seen[link] = true
			if dest, _ := c.target(link); dest == "" {
				out.Code = "DELIVERY_BLOCKED"
				return out
			}
		}
		out.URLs = links
		if len(links) == 1 {
			out.URL = links[0]
		}
	default:
		out.Code = "UNKNOWN_STATUS"
	}
	return out
}
