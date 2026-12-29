package accountread

import (
	"context"
	"encoding/json"
	"regexp"

	"relay/internal/provider/publicstatus"
)

const starAccountURL = "https://starcreateai.com/api/open/v1/account"

// Keep decimal amounts exact, including a real zero and any trailing zeroes.
var starBeans = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})(\.[0-9]{1,12})?$`)

func (c *Client) starcreate(ctx context.Context, key string) Snapshot {
	// The catalogue is anonymous. Its success says nothing about the key.
	// Fetch it independently so that a slow catalogue cannot mask the balance.
	type catalogResult struct {
		report publicstatus.Report
		err    error
	}
	catalog := make(chan catalogResult, 1)
	go func() {
		report, err := c.public.Read(ctx, "starcreate")
		catalog <- catalogResult{report, err}
	}()

	var s Snapshot
	var account struct {
		Beans json.Number `json:"balanceBeans"`
	}
	body, err := c.get(ctx, starAccountURL, "Authorization", "Bearer "+key)
	switch {
	case err != nil:
		s.Errors = append(s.Errors, "星创余额读取失败，"+err.Error())
	case json.Unmarshal(body, &account) != nil || !starBeans.MatchString(account.Beans.String()):
		s.Errors = append(s.Errors, "星创未返回有效的欢乐豆余额")
	default:
		// https://starcreateai.com/developers/#authentication
		// Shared keys can report the same wallet. Never infer a remaining key
		// quota, add balances together or derive a CNY conversion here.
		s.Authenticated = true
		s.Balance = &Balance{Amount: account.Beans.String(), Unit: "豆"}
		s.Warnings = append(s.Warnings, "共享 Key 显示账户余额，独立 Key 显示自身余额。共享余额不代表该 Key 的剩余额度。")
	}
	result := <-catalog
	if result.err != nil {
		s.Errors = append(s.Errors, "星创公开模型和价格读取失败")
	} else {
		s.CatalogSource = "public"
		s.Items = result.report.Items
		if result.report.Warning != "" {
			s.Warnings = append(s.Warnings, result.report.Warning)
		}
	}
	return s
}
