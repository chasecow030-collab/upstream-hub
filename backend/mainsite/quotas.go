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

func (row quotaRow) quota() AccountQuota {
	return AccountQuota{FiveHour: row.window("5h"), SevenDay: row.window("7d")}
}

// lite=1 supplies both the stored usage and the scheduling fields. Ignore
// credentials, notes, error messages and other private account properties.
type accountRow struct {
	quotaRow
	Name        string     `json:"name"`
	Platform    string     `json:"platform"`
	GroupIDs    []int64    `json:"group_ids"`
	Status      string     `json:"status"`
	Schedulable *bool      `json:"schedulable"`
	RateReset   *time.Time `json:"rate_limit_reset_at"`
	OverloadEnd *time.Time `json:"overload_until"`
	TempEnd     *time.Time `json:"temp_unschedulable_until"`
}

type quotaPage struct {
	Items []accountRow `json:"items"`
	Total *int         `json:"total"`
	Page  int          `json:"page"`
}

func readQuotaPage(resp *http.Response) (quotaPage, error) {
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return quotaPage{}, errAccountAuth
	case http.StatusForbidden:
		return quotaPage{}, errListForbidden
	case http.StatusNotFound:
		return quotaPage{}, errListMissing
	default:
		return quotaPage{}, errors.New("主站账号列表暂不可用")
	}
	var result struct {
		Code int       `json:"code"`
		Data quotaPage `json:"data"`
	}
	const limit = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit || !json.Valid(body) {
		return quotaPage{}, errors.New("主站账号列表响应过大或无效")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&result) != nil || result.Code != 0 || result.Data.Items == nil || result.Data.Total == nil || *result.Data.Total < 0 {
		return quotaPage{}, errors.New("主站账号列表数据不完整")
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
	quotas := make(map[int64]AccountQuota)
	err = walkAccounts(ctx, base, key, jwt, func(row accountRow) error {
		quotas[row.ID] = row.quota()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return quotas, nil
}

// Visit one page at a time so raw account records never need to be cached.
// Reject partial snapshots instead of reporting a misleading total.
func walkAccounts(ctx context.Context, base, key, jwt string, visit func(accountRow) error) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	seen := make(map[int64]struct{})
	total := -1
	for page := 1; page <= 100; page++ {
		endpoint := fmt.Sprintf("%s/api/v1/admin/accounts?lite=1&page=%d&page_size=100&sort_by=id&sort_order=asc", base, page)
		resp, err := get(ctx, endpoint, key, jwt)
		if err != nil {
			return err
		}
		data, err := readQuotaPage(resp)
		if err != nil {
			return err
		}
		if total < 0 {
			total = *data.Total
		}
		if (data.Page != 0 && data.Page != page) || *data.Total != total || len(seen)+len(data.Items) > total {
			return errors.New("主站账号分页不一致，请重试")
		}
		for _, row := range data.Items {
			if _, duplicate := seen[row.ID]; row.ID <= 0 || duplicate {
				return errors.New("主站账号 ID 缺失或重复，请重试")
			}
			seen[row.ID] = struct{}{}
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(seen) == total {
			return nil
		}
		if len(data.Items) == 0 {
			break
		}
	}
	return errors.New("未能完整读取主站账号分页")
}
