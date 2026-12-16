package mainsite

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// AccountSnapshot contains counts and, for authenticated Hub sessions, a
// display-only list. A nil list means details were withheld, [] means empty.
type AccountSnapshot struct {
	Available int           `json:"available"`
	Total     int           `json:"total"`
	Items     []AccountItem `json:"items"`
}

// Keep the browser representation separate from the upstream response.
// Account names can contain personal information. Never pass through errors,
// credentials, or the original account object.
type AccountItem struct {
	ID       int64      `json:"id,string"`
	Name     string     `json:"name"`
	Platform string     `json:"platform"`
	Group    string     `json:"group"`
	State    string     `json:"state"`
	Until    *time.Time `json:"until,omitempty"`
}

type accountAvailability struct {
	Name        string `json:"account_name"`
	Platform    string `json:"platform"`
	Group       string `json:"group_name"`
	Status      string `json:"status"`
	Available   *bool  `json:"is_available"`
	HasError    bool   `json:"has_error"`
	Limited     bool   `json:"is_rate_limited"`
	Overloaded  bool   `json:"is_overloaded"`
	RateReset   string `json:"rate_limit_reset_at"`
	OverloadEnd string `json:"overload_until"`
	TempEnd     string `json:"temp_unschedulable_until"`
}

func restrictionEnd(value string) *time.Time {
	end, err := time.Parse(time.RFC3339, value)
	if err != nil || end.IsZero() {
		return nil
	}
	return &end
}

func (a accountAvailability) state() (string, *time.Time) {
	if *a.Available {
		return "available", nil
	}
	if a.HasError {
		return "error", nil
	}
	switch strings.ToLower(strings.TrimSpace(a.Status)) {
	case "error":
		return "error", nil
	case "inactive", "disabled", "paused", "stop", "stopped":
		return "paused", nil
	}
	if a.Limited {
		return "limited", restrictionEnd(a.RateReset)
	}
	if a.Overloaded {
		return "overloaded", restrictionEnd(a.OverloadEnd)
	}
	if until := restrictionEnd(a.TempEnd); until != nil {
		return "temporary", until
	}
	// The snapshot does not always explain why an active account is blocked.
	return "unavailable", nil
}

// LoadAccounts reads a single site-wide snapshot, independent of the group
// history window. No user session, account management or login is involved.
func LoadAccounts(ctx context.Context, includeDetails bool) (AccountSnapshot, error) {
	base, key, jwt, err := adminConfig()
	if err != nil {
		return AccountSnapshot{}, err
	}
	resp, err := get(ctx, base+"/api/v1/admin/ops/account-availability", key, jwt)
	if err != nil {
		return AccountSnapshot{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusUnauthorized:
		return AccountSnapshot{}, errors.New("主站未授权读取账号可用性")
	case http.StatusNotFound:
		return AccountSnapshot{}, errors.New("主站未提供账号可用性接口")
	default:
		return AccountSnapshot{}, errors.New("主站账号监控暂不可用")
	}

	const limit = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return AccountSnapshot{}, errors.New("主站账号数据过大或读取失败")
	}
	return parseAccounts(body, includeDetails)
}

func parseAccounts(body []byte, includeDetails bool) (AccountSnapshot, error) {
	// The map keys are unique account IDs. Group totals can overlap.
	var payload struct {
		Code int `json:"code"`
		Data struct {
			Enabled *bool                         `json:"enabled"`
			Account map[int64]accountAvailability `json:"account"`
		} `json:"data"`
	}
	invalid := errors.New("主站返回的账号数据不完整")
	if json.Unmarshal(body, &payload) != nil || payload.Code != 0 || payload.Data.Enabled == nil {
		return AccountSnapshot{}, invalid
	}
	if !*payload.Data.Enabled {
		return AccountSnapshot{}, errors.New("主站实时监控未启用")
	}
	if payload.Data.Account == nil {
		return AccountSnapshot{}, invalid
	}
	snapshot := AccountSnapshot{Total: len(payload.Data.Account)}
	if includeDetails {
		snapshot.Items = make([]AccountItem, 0, snapshot.Total)
	}
	for id, account := range payload.Data.Account {
		if id <= 0 || account.Available == nil {
			return AccountSnapshot{}, invalid
		}
		if *account.Available {
			snapshot.Available++
		}
		if includeDetails {
			state, until := account.state()
			snapshot.Items = append(snapshot.Items, AccountItem{
				ID:       id,
				Name:     strings.TrimSpace(account.Name),
				Platform: strings.TrimSpace(account.Platform),
				Group:    strings.TrimSpace(account.Group),
				State:    state,
				Until:    until,
			})
		}
	}
	sort.Slice(snapshot.Items, func(i, j int) bool {
		return snapshot.Items[i].ID < snapshot.Items[j].ID
	})
	return snapshot, nil
}
