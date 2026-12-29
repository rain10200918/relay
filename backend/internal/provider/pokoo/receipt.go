package pokoo

import (
	"encoding/json"
	"net/http"
	"strconv"

	"relay/internal/provider"
)

type object map[string]json.RawMessage

func (o object) text(key string) string {
	var s string
	if json.Unmarshal(o[key], &s) != nil {
		return ""
	}
	return s
}

func (o object) hasError() bool {
	raw := string(o["error"])
	return raw != "" && raw != "null" && raw != `""`
}

func (c *Client) receipt(r response, media, model, id string) provider.Result {
	out := provider.Result{ID: id, Status: "unknown"}
	post := id == ""
	switch r.status {
	case http.StatusTooManyRequests:
		out.Code = "RATE_LIMITED"
		out.RetryAfter = r.retry
		if !post {
			out.Status = "throttled"
		}
		return out
	case http.StatusUnauthorized:
		out.Code = "UNAUTHORIZED"
		return out
	case http.StatusNotFound:
		out.Code = "NOT_FOUND"
		return out
	}
	var row object
	if !uniqueJSON(r.body) || json.Unmarshal(r.body, &row) != nil || row == nil {
		out.Code = "INVALID_RESPONSE"
		return out
	}
	if post && row["id"] == nil && row["status"] == nil && row.hasError() {
		switch r.status {
		case 400:
			return provider.Result{Status: "rejected", Code: "INVALID_PARAMETERS"}
		case 402:
			return provider.Result{Status: "rejected", Code: "INSUFFICIENT_BALANCE"}
		}
	}
	if r.status != 200 && !(post && (r.status == 201 || r.status == 202)) {
		out.Code = "HTTP_" + strconv.Itoa(r.status)
		return out
	}
	uid := row.text("id")
	if !taskID.MatchString(uid) || !post && uid != id || row["model"] != nil && row.text("model") != model {
		out.Code = "TASK_MISMATCH"
		return out
	}
	out.ID = uid
	// Never treat a public catalog price, quoted points or a successful
	// generation alone as an invoice. Only this loopback fixture has one.
	if raw := row["mock_charge_points"]; c.mock && raw != nil {
		if !positive(json.Number(raw)) {
			out.Code = "INVALID_PRICE"
			return out
		}
		out.Beans = string(raw)
	}
	status := row.text("status")
	if status != "failed" && row.hasError() {
		out.Code = "INCONSISTENT_STATUS"
		return out
	}
	switch status {
	case "submitting", "":
		if media == "video" && (status != "" || post && row["status"] == nil) {
			out.Status = "accepted"
			return out
		}
	case "running":
		if media == "video" {
			out.Status = "running"
			return out
		}
	case "failed":
		out.Status = "failed"
		out.Code = "FAILED"
		if !post && out.Beans != "" {
			out.Status = "refunded"
		}
		return out
	case "completed":
		link := c.artifact(row, uid)
		if link == "" {
			// An unsigned, foreign or missing link is not a usable completion.
			out.Code = "DELIVERY_INCOMPLETE"
			return out
		}
		out.Status, out.URL, out.URLs = "succeeded", link, []string{link}
		return out
	}
	out.Code = "UNKNOWN_STATUS"
	return out
}

func (c *Client) artifact(row object, id string) string {
	for _, k := range []string{"download_url", "video_url", "url", "content_url"} {
		if link := c.mediaURL(row.text(k), id); link != "" {
			return link
		}
	}
	for _, k := range []string{"output", "data"} {
		var embedded object
		if json.Unmarshal(row[k], &embedded) == nil {
			if link := c.mediaURL(embedded.text("url"), id); link != "" {
				return link
			}
		}
	}
	return ""
}
