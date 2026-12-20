package mainsite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func supportsFiveHourQuery(base, key string) bool {
	return strings.HasPrefix(base, "https://") && strings.HasPrefix(key, "adm_sc_")
}

// QueryFiveHour is exclusively for one confirmed interactive request. Even
// without force, Sub2API may refresh its snapshot or upstream credentials.
func QueryFiveHour(ctx context.Context, id int64) (*QuotaWindow, error) {
	base, key, _, err := adminConfig()
	if err != nil {
		return nil, err
	}
	if id <= 0 || !supportsFiveHourQuery(base, key) {
		return nil, errors.New("查询 5h 需要 HTTPS 和受限管理 Key")
	}
	resp, err := get(ctx, fmt.Sprintf("%s/api/v1/admin/accounts/%d/usage", base, id), key, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errors.New("主站未授权读取该账号的用量")
	case http.StatusNotFound:
		return nil, errors.New("账号不存在或超出授权范围")
	case http.StatusTooManyRequests:
		return nil, errors.New("用量查询过于频繁，请稍后重试")
	default:
		return nil, errors.New("主站用量查询暂不可用")
	}
	return readFiveHour(resp.Body)
}

func readFiveHour(r io.Reader) (*QuotaWindow, error) {
	var payload struct {
		Code *int `json:"code"`
		Data *struct {
			UpdatedAt   *time.Time `json:"updated_at"`
			Error       string     `json:"error"`
			ErrorCode   string     `json:"error_code"`
			NeedsReauth bool       `json:"needs_reauth"`
			NeedsVerify bool       `json:"needs_verify"`
			Forbidden   bool       `json:"is_forbidden"`
			Banned      bool       `json:"is_banned"`
			FiveHour    *struct {
				Percent *float64   `json:"utilization"`
				Unknown bool       `json:"utilization_unknown"`
				Reset   *time.Time `json:"resets_at"`
			} `json:"five_hour"`
		} `json:"data"`
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(body) > limit || json.Unmarshal(body, &payload) != nil || payload.Code == nil || *payload.Code != 0 || payload.Data == nil {
		return nil, errors.New("主站用量响应无效")
	}
	d := payload.Data
	if d.Error != "" || d.ErrorCode != "" || d.NeedsReauth || d.NeedsVerify || d.Forbidden || d.Banned {
		return nil, errors.New("主站未能确认最新用量，请稍后重试")
	}
	w := d.FiveHour
	if w == nil || w.Unknown || w.Percent == nil || *w.Percent < 0 {
		return nil, errors.New("主站尚未提供 5h 用量")
	}
	if w.Reset != nil && !w.Reset.After(time.Now()) {
		return nil, errors.New("5h 数据已过重置时间，请等待主站更新")
	}
	// The usage endpoint already reports percentages, including fractional
	// percentages. Only project the 5h fields. The list owns the weekly value.
	return &QuotaWindow{Percent: *w.Percent, ResetAt: w.Reset, SampledAt: d.UpdatedAt}, nil
}
