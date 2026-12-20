// Package mainsite reads the operator's Sub2API instance independently of Hub channels.
package mainsite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type object = map[string]any

// Period adds detail for the Hub status bars. History remains the compact
// list of health labels used by the Telegram chart.
type Period struct {
	Start        *time.Time `json:"start,omitempty"`
	Availability *float64   `json:"availability"`
	Reasons      []string   `json:"reasons,omitempty"`
}

func periodDetails(bucket object, state string, userMode bool) Period {
	health, metrics := obj(bucket["health"]), obj(bucket["metrics"])
	var period Period
	raw := str(bucket, "start", "start_at", "start_time", "bucket_start")
	if start, err := time.Parse(time.RFC3339, raw); err == nil && !start.IsZero() {
		period.Start = &start
	}
	// In user mode request counts can be redacted. Follow the same
	// sample visibility rules as the overall group metrics.
	if !userMode && number(0, metrics["request_count"]) <= 0 {
		return period
	}
	if e := fraction(metrics["error_rate"]); e != nil && (!userMode || label(str(health, "error_rate")) != "无数据") {
		availability := 1 - *e
		period.Availability = &availability
	}
	if state == "警告" || state == "异常" {
		for _, dimension := range []struct{ key, name string }{
			{"error_rate", "请求错误率"}, {"ttft", "首 token 延迟"}, {"cache", "缓存命中率"},
		} {
			grade := label(str(health, dimension.key))
			if grade == "警告" || grade == "异常" {
				period.Reasons = append(period.Reasons, dimension.name+grade)
			}
		}
	}
	return period
}

type Group struct {
	ID           string   `json:"id,omitempty"`
	Name         string   `json:"name"`
	Platform     string   `json:"platform"`
	Rate         float64  `json:"rate"`
	Peak         *float64 `json:"peak"`
	Markup       *float64 `json:"markup"`
	Health       string   `json:"health"`
	Cache        *float64 `json:"cache"`
	Availability *float64 `json:"availability"`
	Latency      *float64 `json:"latency"`
	Reasons      []string `json:"reasons,omitempty"`
	History      []string `json:"history"`
	Periods      []Period `json:"periods,omitempty"`
}
type Report struct {
	Groups  []Group `json:"groups"`
	Warning string  `json:"warning,omitempty"`
	// The Hub administrator can view a separate rate list while the
	// user-scoped matrix is unavailable. Never mix it into Groups.
	RateGroups       []Group `json:"rate_groups,omitempty"`
	TurnstileSiteKey string  `json:"turnstile_site_key,omitempty"`
}

var client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}

func adminConfig() (base, key, jwt string, err error) {
	base = strings.TrimRight(strings.TrimSpace(os.Getenv("MAIN_SITE_URL")), "/")
	key = strings.TrimSpace(os.Getenv("MAIN_SITE_ADMIN_KEY"))
	jwt = strings.TrimSpace(os.Getenv("MAIN_SITE_JWT"))
	uri, err := url.Parse(base)
	if err != nil || uri.Hostname() == "" || uri.User != nil || uri.RawQuery != "" || uri.Fragment != "" || (uri.Scheme != "https" && uri.Scheme != "http") || (key == "" && jwt == "") {
		return "", "", "", errors.New("请在 Hub 服务端配置主站地址和管理员凭据")
	}
	return base, key, jwt, nil
}

func Load(ctx context.Context, window string) (Report, error) {
	return load(ctx, window, false)
}

// LoadDashboard enables rate-only fallback for an authenticated Hub owner.
func LoadDashboard(ctx context.Context, window string) (Report, error) {
	return load(ctx, window, true)
}

func load(ctx context.Context, window string, dashboardOwner bool) (Report, error) {
	report := Report{Groups: []Group{}}
	base, key, jwt, err := adminConfig()
	username := strings.TrimSpace(os.Getenv("MAIN_SITE_USERNAME"))
	password := os.Getenv("MAIN_SITE_PASSWORD")
	_, legacyUserMode := os.LookupEnv("MAIN_SITE_USER_JWT")
	userMode := username != "" || password != "" || legacyUserMode
	if userMode && (username == "" || password == "" || key == "") {
		return report, errors.New("请配置 MAIN_SITE_USERNAME、MAIN_SITE_PASSWORD 和主站分组读取 Key；普通账号监控已改用账号密码自动登录")
	}
	if err != nil {
		return report, err
	}
	if window != "90m" && window != "24h" && window != "7d" && window != "30d" {
		return report, errors.New("统计窗口无效")
	}
	groups, err := read(ctx, base+"/api/v1/admin/groups/all?include_inactive=false", key, jwt, "groups", "items", "results")
	if err != nil {
		return report, fmt.Errorf("分组倍率读取失败：%w", err)
	}
	monitorKey := key
	if jwt != "" {
		monitorKey = ""
	}
	monitorPath := "/api/v1/admin/channel-monitor-v2/matrix"
	var rows []object
	if userMode {
		monitorPath = "/api/v1/channel-monitor-v2/matrix"
		rows, err = readUserMatrix(ctx, base, username, password, window)
	} else {
		rows, err = read(ctx, base+monitorPath+"?group_by=platform_group&range="+window, monitorKey, jwt, "items", "result", "matrix")
	}
	if err != nil {
		if userMode {
			if !dashboardOwner {
				return report, fmt.Errorf("普通账号读取渠道监控失败：%w", err)
			}
			var challenge *verificationRequired
			if errors.As(err, &challenge) {
				report.TurnstileSiteKey = challenge.siteKey
				report.Warning = "验证后可查看分组健康状态和缓存命中率。"
			} else {
				report.Warning = "普通账号暂时无法读取渠道监控，当前仅显示分组倍率。"
				switch LoginErrorCode(err) {
				case "invalid_credentials", "second_factor", "rate_limited", "verification_failed":
					report.Warning = err.Error()
				}
			}
			for _, g := range groups {
				if entry, ok := rateGroup(g); ok {
					report.RateGroups = append(report.RateGroups, entry)
				}
			}
			return report, nil
		}
		report.Warning = "渠道监控 V2 暂不可用：" + err.Error()
	}
	byID := map[string]object{}
	byName := map[[2]string]object{}
	for _, r := range rows {
		if id := str(r, "group_id", "id"); id != "" {
			byID[id] = r
		}
		byName[[2]string{str(r, "platform"), str(r, "group_name", "name")}] = r
	}
	for _, g := range groups {
		entry, ok := rateGroup(g)
		if !ok {
			continue
		}
		row := byID[entry.ID]
		if userMode && row == nil {
			continue // Only publish group IDs returned by the user-scoped endpoint.
		}
		if row == nil {
			row = byName[[2]string{entry.Platform, entry.Name}]
		}
		health, metrics := obj(row["health"]), obj(row["metrics"])
		entry.Health = label(str(health, "overall"))
		if str(health, "overall") == "" {
			entry.Health = label(str(row, "overall"))
		}
		min := number(50, metrics["cache_rate_minimum_sample"], metrics["cache_rate_min_samples"], health["cache_rate_minimum_sample"], health["cache_rate_min_samples"], health["minimum_sample"], obj(health["cache"])["minimum_sample"])
		if min < 1 {
			min = 50
		}
		cacheRated := number(0, metrics["cache_rate_denominator"], row["cache_rate_denominator"]) >= min
		if userMode {
			// User responses redact sample counts after computing health grades.
			cacheRated = label(str(health, "cache")) != "无数据" || num(health["cache_score"]) != nil
		}
		if cacheRated {
			entry.Cache = fraction(metrics["cache_rate"])
		}
		if e := fraction(metrics["error_rate"]); e != nil && (!userMode || label(str(health, "error_rate")) != "无数据") {
			a := 1 - *e
			entry.Availability = &a
		}
		entry.Latency = num(obj(metrics["ttft"])["avg_ms"])
		if report.Warning == "" && entry.Health != "健康" {
			entry.Reasons = healthReasons(row, health, metrics, entry, userMode)
		}
		buckets, _ := row["buckets"].([]any)
		if len(buckets) > 30 {
			buckets = buckets[len(buckets)-30:]
		}
		for _, b := range buckets {
			bucket := obj(b)
			state := "无数据"
			if userMode || number(0, obj(bucket["metrics"])["request_count"]) > 0 {
				state = label(str(obj(bucket["health"]), "overall"))
			}
			entry.History = append(entry.History, state)
			entry.Periods = append(entry.Periods, periodDetails(bucket, state, userMode))
		}
		report.Groups = append(report.Groups, entry)
	}
	return report, nil
}

func rateGroup(g object) (Group, bool) {
	rate := num(g["rate_multiplier"])
	status := strings.ToLower(str(g, "status"))
	if rate == nil || !(status == "" || status == "active" || status == "enabled" || status == "启用" || status == "运行中") {
		return Group{}, false
	}
	entry := Group{ID: str(g, "id", "group_id"), Name: str(g, "name", "group_name"), Platform: str(g, "platform"),
		Rate: *rate, Health: "无数据", History: []string{}}
	if entry.Name == "" {
		entry.Name = entry.ID
	}
	if enabled(g["peak_rate_enabled"]) {
		entry.Peak = num(g["peak_rate_multiplier"])
	}
	if enabled(g["dynamic_rate_enabled"]) {
		entry.Markup = num(g["dynamic_rate_markup"])
	}
	return entry, true
}

func healthReasons(row, health, metrics object, entry Group, userMode bool) []string {
	if row == nil {
		return []string{"当前窗口没有该分组的监控记录"}
	}
	var reasons []string
	for _, dimension := range []struct {
		key, name string
		value     *float64
		scale     float64
		unit      string
	}{
		{"error_rate", "请求错误率", fraction(metrics["error_rate"]), 100, "%"},
		{"ttft", "首 token 延迟", entry.Latency, 1, " ms（平均）"},
		{"cache", "缓存命中率", entry.Cache, 100, "%"},
	} {
		state := label(str(health, dimension.key))
		if state != "警告" && state != "异常" {
			continue
		}
		reason := dimension.name + "被评为" + state
		if dimension.value != nil {
			reason += fmt.Sprintf("，%.1f%s", *dimension.value*dimension.scale, dimension.unit)
		}
		reasons = append(reasons, reason)
	}
	if len(reasons) > 0 {
		return reasons
	}
	if entry.Health == "无数据" {
		if userMode {
			return []string{"主站尚未给出该分组的健康判定"}
		}
		count := num(metrics["request_count"])
		if count != nil && *count == 0 {
			return []string{"当前窗口记录到 0 次请求"}
		}
		if min := num(health["minimum_sample"]); count != nil && min != nil && *count < *min {
			return []string{fmt.Sprintf("当前窗口 %.0f 次请求，健康评估至少需要 %.0f 次", *count, *min)}
		}
		return []string{"主站尚未给出该分组的健康判定"}
	}
	return []string{"主站给出了整体评级，未返回具体异常指标"}
}

func get(ctx context.Context, endpoint, key, jwt string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("地址无效")
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("x-api-key", key)
	} else {
		req.Header.Set("Authorization", "Bearer "+jwt)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("请求失败或超时")
	}
	return resp, nil
}

func read(ctx context.Context, endpoint, key, jwt string, keys ...string) ([]object, error) {
	resp, err := get(ctx, endpoint, key, jwt)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// Never pass upstream error bodies, which may reflect secrets, to
	// the dashboard or Telegram. Keep the status for session renewal.
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{code: resp.StatusCode}
	}
	const limit = 16 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) > limit {
		return nil, errors.New("主站响应过大或读取失败")
	}
	var payload any
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if dec.Decode(&payload) != nil {
		return nil, errors.New("主站返回了无效 JSON")
	}
	items, found := list(payload, append([]string{"data"}, keys...), 0)
	if !found {
		return nil, errors.New("主站响应缺少分组列表")
	}
	return items, nil
}

func list(v any, keys []string, depth int) ([]object, bool) {
	if depth > 10 {
		return nil, false
	}
	if values, ok := v.([]any); ok {
		rows := make([]object, 0, len(values))
		for _, item := range values {
			if x := obj(item); x != nil {
				rows = append(rows, x)
			}
		}
		return rows, true
	}
	for _, key := range keys {
		if next := obj(v)[key]; next != nil {
			if rows, ok := list(next, keys, depth+1); ok {
				return rows, true
			}
		}
	}
	return nil, false
}
func obj(v any) object { r, _ := v.(map[string]any); return r }
func str(row object, keys ...string) string {
	for _, k := range keys {
		switch v := row[k].(type) {
		case string:
			if t := strings.TrimSpace(v); t != "" {
				return t
			}
		case json.Number:
			return v.String()
		}
	}
	return ""
}
func num(v any) *float64 {
	var s string
	switch t := v.(type) {
	case string:
		s = t
	case json.Number:
		s = t.String()
	default:
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}
func number(def float64, values ...any) float64 {
	for _, v := range values {
		if f := num(v); f != nil {
			return *f
		}
	}
	return def
}
func fraction(v any) *float64 {
	f := num(v)
	if f == nil || *f < 0 || *f > 1 {
		return nil
	}
	return f
}
func enabled(v any) bool {
	switch strings.ToLower(fmt.Sprint(v)) {
	case "true", "1", "on", "yes":
		return true
	}
	return false
}
func label(s string) string {
	switch strings.ToLower(s) {
	case "healthy", "ok":
		return "健康"
	case "warning", "degraded":
		return "警告"
	case "critical", "error", "unhealthy":
		return "异常"
	}
	return "无数据"
}
