package pricing

import (
	"regexp"
	"strings"

	"relay/internal/fault"
)

// Conversions are native units per yuan for the operator's margin preview.
// Empty means unconfigured. Decimals travel as strings to preserve precision.
type Conversions struct {
	Version int64  `json:"version"`
	Bean    string `json:"bean"`
	Point   string `json:"point"`
}

var conversionRate = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,6})?$`)

func (c Conversions) Validate() error {
	if c.Version < 0 || c.Version >= 1<<53-1 {
		return fault.New(400, "invalid_version", "请重新加载最新换算参数。")
	}
	for _, v := range []string{c.Bean, c.Point} {
		if v != "" && (!conversionRate.MatchString(v) || strings.Trim(v, "0.") == "") {
			return fault.New(400, "invalid_conversion", "每元兑换数量须为正数，整数最多 9 位、小数最多 6 位。留空可取消设置。")
		}
	}
	return nil
}
