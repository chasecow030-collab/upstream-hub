package mainsite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// AccountSnapshot contains counts and, for authenticated Hub sessions, a
// display-only list. A nil list means details were withheld, [] means empty.
type AccountSnapshot struct {
	Available int                    `json:"available"`
	Total     int                    `json:"total"`
	Items     []AccountItem          `json:"items"`
	Quotas    map[int64]AccountQuota `json:"quotas,omitempty"`
}

// Keep the browser representation separate from the upstream response.
// Account names can contain personal information. Never pass through errors,
// credentials, or the original account object.
type AccountItem struct {
	ID               int64      `json:"id,string"`
	Name             string     `json:"name"`
	Platform         string     `json:"platform"`
	Group            string     `json:"group"`
	GroupID          int64      `json:"groupId,string,omitempty"`
	State            string     `json:"state"`
	Until            *time.Time `json:"until,omitempty"`
	CanQueryFiveHour bool       `json:"canQueryFiveHour,omitempty"`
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

var (
	errOpsForbidden  = errors.New("主站拒绝读取账号监控（403）")
	errOpsMissing    = errors.New("主站未提供账号可用性接口（404）")
	errOpsDisabled   = errors.New("主站实时监控未启用")
	errListForbidden = errors.New("主站拒绝读取账号列表（403）")
	errListMissing   = errors.New("主站未提供账号列表接口（404）")
	errAccountAuth   = errors.New("主站账号接口认证失败（401），请核对 Hub 的管理凭据")
)

// Scoped keys may allow the account list without granting access to Ops.
// Never switch credentials or log in to obtain broader access.
func LoadAccounts(ctx context.Context, includeDetails bool) (AccountSnapshot, error) {
	base, key, jwt, err := adminConfig()
	if err != nil {
		return AccountSnapshot{}, err
	}
	if strings.HasPrefix(key, "adm_sc_") {
		snapshot, listErr := accountsFromList(ctx, base, key, jwt, includeDetails)
		if listErr != errListForbidden && listErr != errListMissing {
			return snapshot, listErr
		}
		// Preserve monitoring for keys that have Ops access only.
		snapshot, err = accountsFromOps(ctx, base, key, jwt, includeDetails)
		if err != nil {
			return AccountSnapshot{}, fmt.Errorf("%v，%w", listErr, err)
		}
		return snapshot, nil
	}
	snapshot, opsErr := accountsFromOps(ctx, base, key, jwt, includeDetails)
	if opsErr != errOpsForbidden && opsErr != errOpsMissing && opsErr != errOpsDisabled {
		return snapshot, opsErr
	}
	snapshot, err = accountsFromList(ctx, base, key, jwt, includeDetails)
	if err != nil {
		return AccountSnapshot{}, fmt.Errorf("%v，%w", opsErr, err)
	}
	return snapshot, nil
}

func accountsFromOps(ctx context.Context, base, key, jwt string, includeDetails bool) (AccountSnapshot, error) {
	resp, err := get(ctx, base+"/api/v1/admin/ops/account-availability", key, jwt)
	if err != nil {
		return AccountSnapshot{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return AccountSnapshot{}, errAccountAuth
	case http.StatusForbidden:
		return AccountSnapshot{}, errOpsForbidden
	case http.StatusNotFound:
		return AccountSnapshot{}, errOpsMissing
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
		return AccountSnapshot{}, errOpsDisabled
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

// Mirror Sub2API's Ops availability rules at one instant across all pages.
// A restriction that has already expired no longer blocks scheduling.
func (row accountRow) state(now time.Time) (string, *time.Time, error) {
	status := strings.ToLower(strings.TrimSpace(row.Status))
	if status == "" || row.Schedulable == nil {
		return "", nil, errors.New("主站账号列表缺少状态或调度信息")
	}
	switch status {
	case "error":
		return "error", nil, nil
	case "inactive", "disabled", "paused", "stop", "stopped":
		return "paused", nil, nil
	}
	switch {
	case row.RateReset != nil && now.Before(*row.RateReset):
		return "limited", row.RateReset, nil
	case row.OverloadEnd != nil && now.Before(*row.OverloadEnd):
		return "overloaded", row.OverloadEnd, nil
	case row.TempEnd != nil && now.Before(*row.TempEnd):
		return "temporary", row.TempEnd, nil
	case status == "active" && *row.Schedulable:
		return "available", nil, nil
	default:
		return "unavailable", nil, nil
	}
}

func accountsFromList(ctx context.Context, base, key, jwt string, includeDetails bool) (AccountSnapshot, error) {
	var snapshot AccountSnapshot
	if includeDetails {
		snapshot.Items = []AccountItem{}
		snapshot.Quotas = make(map[int64]AccountQuota)
	}
	now := time.Now()
	err := walkAccounts(ctx, base, key, jwt, func(row accountRow) error {
		state, until, err := row.state(now)
		if err != nil {
			return err
		}
		snapshot.Total++
		if state == "available" {
			snapshot.Available++
		}
		if includeDetails {
			item := AccountItem{
				ID: row.ID, Name: strings.TrimSpace(row.Name), Platform: strings.TrimSpace(row.Platform),
				State: state, Until: until,
				CanQueryFiveHour: supportsFiveHourQuery(base, key) && strings.EqualFold(row.Platform, "openai") && strings.EqualFold(row.Type, "oauth"),
			}
			if len(row.GroupIDs) > 0 && row.GroupIDs[0] > 0 {
				item.GroupID = row.GroupIDs[0]
			}
			snapshot.Items = append(snapshot.Items, item)
			snapshot.Quotas[row.ID] = row.quota()
		}
		return nil
	})
	if err != nil {
		return AccountSnapshot{}, err
	}
	sort.Slice(snapshot.Items, func(i, j int) bool {
		return snapshot.Items[i].ID < snapshot.Items[j].ID
	})
	return snapshot, nil
}
