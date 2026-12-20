package mainsite

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestQuotaSnapshotsReadOnly(t *testing.T) {
	t.Setenv("MAIN_SITE_URL", "https://example.invalid")
	t.Setenv("MAIN_SITE_ADMIN_KEY", "test-key")
	previous := client
	t.Cleanup(func() { client = previous })
	calls := 0
	client = &http.Client{Transport: monitorTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/admin/accounts" || r.Body != nil ||
			r.URL.Query().Get("lite") != "1" || r.Header.Get("x-api-key") != "test-key" {
			t.Fatal("expected a read-only account list")
		}
		var body string
		switch r.URL.Query().Get("page") {
		case "1":
			body = `{"code":0,"data":{"total":2,"page":1,"items":[{"id":11,"credentials":{"token":"secret"},"extra":{"codex_5h_used_percent":0,"codex_7d_used_percent":"83.4","codex_usage_updated_at":"2026-12-16T04:00:00Z","codex_5h_reset_after_seconds":1800,"private":"secret"}}]}}`
		case "2":
			body = `{"code":0,"data":{"total":2,"page":2,"items":[{"id":12,"session_window_end":"2026-12-16T12:00:00Z","extra":{"session_window_utilization":0.8,"passive_usage_7d_utilization":"0.25","passive_usage_7d_reset":1800000000}}]}}`
		default:
			t.Fatal("unexpected page")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	q, err := LoadQuotas(context.Background())
	if err != nil || calls != 2 || len(q) != 2 {
		t.Fatalf("unexpected snapshot count, calls %d, err %v", calls, err)
	}
	a, b := q[11], q[12]
	if a.FiveHour == nil || a.FiveHour.Percent != 0 || a.FiveHour.ResetAt == nil || a.FiveHour.ResetAt.Minute() != 30 ||
		a.SevenDay == nil || a.SevenDay.Percent != 83.4 {
		t.Fatal("invalid Codex quota or relative reset")
	}
	if b.FiveHour == nil || b.FiveHour.Percent != 80 || b.SevenDay == nil || b.SevenDay.Percent != 25 ||
		b.SevenDay.ResetAt == nil || b.SevenDay.ResetAt.Unix() != 1800000000 {
		t.Fatal("invalid passive usage conversion")
	}
	raw, err := json.Marshal(q)
	if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "credentials") {
		t.Fatal("unexpected quota output")
	}
}

func TestScopedQuotaRateLimitDoesNotImplyFiveHourUsage(t *testing.T) {
	const body = `{"code":0,"data":{"total":1,"page":1,"items":[{
		"id":23,"status":"active","schedulable":true,
		"rate_limit_reset_at":"2026-12-16T06:00:00Z",
		"extra":{"codex_usage_updated_at":"2026-12-16T04:00:00Z",
			"codex_7d_used_percent":21,"codex_7d_reset_at":"2026-12-20T04:00:00Z"}
	}]}}`
	page, err := readQuotaPage(&http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	if err != nil || len(page.Items) != 1 || page.Items[0].RateReset == nil {
		t.Fatalf("expected one account with a rate limit reset, err %v", err)
	}
	q := page.Items[0].quota()
	if q.FiveHour != nil || q.SevenDay == nil || q.SevenDay.Percent != 21 || q.SevenDay.SampledAt == nil {
		t.Fatal("a weekly snapshot and rate limit cannot establish 5h usage")
	}
	raw, err := json.Marshal(q)
	if err != nil || strings.Contains(string(raw), "fiveHour") {
		t.Fatal("missing 5h usage must be omitted")
	}
}

func TestQuotaMissingAndCost(t *testing.T) {
	row := quotaRow{Extra: object{"codex_5h_used_percent": "invalid", "passive_usage_7d_utilization": "NaN"}}
	if row.window("5h") != nil || row.window("7d") != nil {
		t.Fatal("missing measurements must not appear as zero")
	}
	row.WeeklyUsed, row.WeeklyLimit = "25", "100"
	if q := row.window("7d"); q == nil || q.Percent != 25 || q.LimitUSD == nil || *q.LimitUSD != 100 {
		t.Fatal("invalid weekly spend")
	}
	_, err := readQuotaPage(&http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("private"))})
	if err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("expected sanitized error")
	}
}
