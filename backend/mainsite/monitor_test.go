package mainsite

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type monitorTransport func(*http.Request) (*http.Response, error)

func (f monitorTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestMonitorErrorHidesUpstreamBody(t *testing.T) {
	loginTransport(t, func(r *http.Request) (*http.Response, error) {
		return jsonResponse(403, `{"message":"private value","error":{"detail":"secret"}}`)
	})
	_, err := read(context.Background(), "https://example.invalid/groups", "dummy", "")
	if err == nil || err.Error() != "主站 HTTP 403" {
		t.Fatalf("unexpected monitor error: %v", err)
	}
}

func TestUserMatrix(t *testing.T) {
	t.Setenv("MAIN_SITE_URL", "https://example.invalid")
	t.Setenv("MAIN_SITE_ADMIN_KEY", "group-key")
	t.Setenv("MAIN_SITE_JWT", "old-admin-session")
	t.Setenv("MAIN_SITE_USER_JWT", "expired-manual-token")
	t.Setenv("MAIN_SITE_USERNAME", "monitor@example.invalid")
	t.Setenv("MAIN_SITE_PASSWORD", "monitor-password")
	resetUserSession(t)
	previous := client
	t.Cleanup(func() { client = previous })
	matrixStatus := 200
	client = &http.Client{Transport: monitorTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		status := 200
		switch r.URL.Path {
		case "/api/v1/settings/public":
			body = `{"data":{"turnstile_enabled":false}}`
		case "/api/v1/auth/login":
			body = `{"code":0,"data":{"access_token":"user-session","expires_in":3600}}`
		case "/api/v1/admin/groups/all":
			if r.Header.Get("x-api-key") != "group-key" || r.Header.Get("Authorization") != "" {
				t.Fatal("incorrect group credentials")
			}
			body = `{"data":[{"id":1,"name":"visible","rate_multiplier":2},{"id":2,"name":"hidden","rate_multiplier":1}]}`
		case "/api/v1/channel-monitor-v2/matrix":
			if r.Header.Get("Authorization") != "Bearer user-session" || r.Header.Get("x-api-key") != "" || r.URL.Query().Get("group_by") != "platform_group" || r.URL.Query().Get("range") != "7d" {
				t.Fatal("incorrect matrix request")
			}
			body = `{"data":{"items":[{"group_id":1,"health":{"overall":"healthy","cache":"healthy","error_rate":"healthy"},"metrics":{"cache_rate":0.8,"error_rate":0,"cache_rate_denominator":0},"buckets":[{"metrics":{"request_count":0},"health":{"overall":"warning"}}]}]}}`
			status = matrixStatus
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	report, err := Load(context.Background(), "7d")
	if err != nil || len(report.Groups) != 1 {
		t.Fatalf("report %+v, error %v", report, err)
	}
	g := report.Groups[0]
	if g.Name != "visible" || g.Health != "健康" || g.Cache == nil || *g.Cache != 0.8 || g.Availability == nil || *g.Availability != 1 || len(g.History) != 1 || g.History[0] != "警告" {
		t.Fatalf("unexpected group %+v", g)
	}
	matrixStatus = 401
	report, err = Load(context.Background(), "7d")
	if err == nil || len(report.Groups) != 0 {
		t.Fatal("expired user session exposed groups")
	}
}

func TestPeriodDetails(t *testing.T) {
	bucket := object{
		"start":   "2026-12-16T08:00:00Z",
		"health":  object{"overall": "warning", "ttft": "warning", "error_rate": "healthy"},
		"metrics": object{"request_count": "0", "error_rate": "0.125"},
	}
	p := periodDetails(bucket, "警告", true)
	if p.Start == nil || p.Availability == nil || *p.Availability != 0.875 || len(p.Reasons) != 1 || p.Reasons[0] != "首 token 延迟警告" {
		t.Fatalf("unexpected user period %+v", p)
	}
	if periodDetails(bucket, "无数据", false).Availability != nil {
		t.Error("no samples must not produce an availability")
	}
	bucket["health"] = object{"overall": "warning"}
	bucket["start"] = "private"
	p = periodDetails(bucket, "警告", true)
	if p.Start != nil || p.Availability != nil || len(p.Reasons) != 0 {
		t.Fatalf("unexpected data without a health grade %+v", p)
	}
}
