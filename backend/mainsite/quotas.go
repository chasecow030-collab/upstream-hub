package mainsite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"
)

// QuotaWindow contains a measured percentage, or the account's configured USD
// limit and cost when the provider does not publish a percentage.
type QuotaWindow struct {
	Percent   float64    `json:"percent"`
	UsedUSD   *float64   `json:"usedUSD,omitempty"`
	LimitUSD  *float64   `json:"limitUSD,omitempty"`
	ResetAt   *time.Time `json:"resetAt,omitempty"`
	SampledAt *time.Time `json:"sampledAt,omitempty"`
}

type AccountQuota struct {
	FiveHour *QuotaWindow `json:"fiveHour,omitempty"`
	SevenDay *QuotaWindow `json:"sevenDay,omitempty"`
}

// Decode only fields used to project the quota. Do not expose this DTO to Hub clients.
type quotaRow struct {
	ID            int64  `json:"id"`
	Extra         object `json:"extra"`
	SessionEnd    string `json:"session_window_end"`
	WindowCost    any    `json:"current_window_cost"`
	WindowLimit   any    `json:"window_cost_limit"`
	WeeklyUsed    any    `json:"quota_weekly_used"`
	WeeklyLimit   any    `json:"quota_weekly_limit"`
	WeeklyResetAt string `json:"quota_weekly_reset_at"`
}

func quotaTime(raw string) *time.Time {
	if t := restrictionEnd(raw); t != nil {
		return t
	}
	seconds, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || seconds <= 0 || seconds > 253402300799 {
		return nil
	}
	t := time.Unix(seconds, 0).UTC()
	return &t
}

func (row quotaRow) window(span string) *QuotaWindow {
	x := row.Extra
	prefix := "codex_" + span
	if p := num(x[prefix+"_used_percent"]); p != nil && *p >= 0 && *p <= 100 {
		sampled := quotaTime(str(x, "codex_usage_updated_at"))
		reset := quotaTime(str(x, prefix+"_reset_at"))
		// Relative resets must be anchored to the sample, never to a Hub poll.
		if reset == nil && sampled != nil {
			if seconds := num(x[prefix+"_reset_after_seconds"]); seconds != nil && *seconds > 0 && *seconds <= 7*86400 {
				end := sampled.Add(time.Duration(*seconds) * time.Second)
				if end.Year() <= 9999 {
					reset = &end
				}
			}
		}
		return &QuotaWindow{Percent: *p, ResetAt: reset, SampledAt: sampled}
	}

	ratio, reset := fraction(x["session_window_utilization"]), quotaTime(row.SessionEnd)
	used, limit := num(row.WindowCost), num(row.WindowLimit)
	if span == "7d" {
		ratio = fraction(x["passive_usage_7d_utilization"])
		reset = quotaTime(str(x, "passive_usage_7d_reset"))
		used, limit = num(row.WeeklyUsed), num(row.WeeklyLimit)
	}
	if ratio != nil {
		return &QuotaWindow{Percent: *ratio * 100, ResetAt: reset, SampledAt: quotaTime(str(x, "passive_usage_sampled_at"))}
	}
	if used == nil || limit == nil || *used < 0 || *limit <= 0 {
		return nil
	}
	if span == "7d" {
		reset = quotaTime(row.WeeklyResetAt)
	}
	percent := *used / *limit * 100
	if math.IsInf(percent, 0) {
		return nil
	}
	return &QuotaWindow{Percent: percent, UsedUSD: used, LimitUSD: limit, ResetAt: reset}
}

type quotaPage struct {
	Items []quotaRow `json:"items"`
	Total *int       `json:"total"`
	Page  int        `json:"page"`
}

func readQuotaPage(resp *http.Response) (quotaPage, error) {
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return quotaPage{}, errors.New("主站未授权读取账号额度")
	default:
		return quotaPage{}, errors.New("主站账号额度暂不可用")
	}
	var result struct {
		Code int       `json:"code"`
		Data quotaPage `json:"data"`
	}
	const limit = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit || !json.Valid(body) {
		return quotaPage{}, errors.New("主站额度响应过大或无效")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&result) != nil || result.Code != 0 || result.Data.Items == nil || result.Data.Total == nil || *result.Data.Total < 0 {
		return quotaPage{}, errors.New("主站额度数据不完整")
	}
	return result.Data, nil
}

// LoadQuotas uses stored snapshots only. The active usage endpoints can
// refresh upstream credentials and write back measurements, so never call them.
func LoadQuotas(ctx context.Context) (map[int64]AccountQuota, error) {
	base, key, jwt, err := adminConfig()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	quotas := make(map[int64]AccountQuota)
	for page := 1; page <= 100; page++ {
		endpoint := fmt.Sprintf("%s/api/v1/admin/accounts?lite=1&page=%d&page_size=100&sort_by=id&sort_order=asc", base, page)
		resp, err := get(ctx, endpoint, key, jwt)
		if err != nil {
			return nil, err
		}
		data, err := readQuotaPage(resp)
		if err != nil {
			return nil, err
		}
		if data.Page != 0 && data.Page != page {
			return nil, errors.New("主站额度分页不一致")
		}
		before := len(quotas)
		for _, row := range data.Items {
			if row.ID > 0 {
				quotas[row.ID] = AccountQuota{FiveHour: row.window("5h"), SevenDay: row.window("7d")}
			}
		}
		if len(quotas) >= *data.Total {
			return quotas, nil
		}
		if len(quotas) == before {
			break
		}
	}
	return nil, errors.New("未能完整读取主站额度分页")
}
