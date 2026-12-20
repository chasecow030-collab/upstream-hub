package mainsite

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestFiveHourMeasuredPercent(t *testing.T) {
	sample := time.Now().UTC().Truncate(time.Second)
	reset := sample.Add(2 * time.Hour)
	for _, percent := range []float64{0, 0.5, 83.25, 100, 105} {
		body := fmt.Sprintf(`{"code":0,"data":{"updated_at":%q,"five_hour":{"utilization":%g,"resets_at":%q,"private":"secret"},"seven_day":{"utilization":42},"token":"secret"}}`,
			sample.Format(time.RFC3339), percent, reset.Format(time.RFC3339))
		window, err := readFiveHour(strings.NewReader(body))
		if err != nil || window == nil || window.Percent != percent ||
			window.SampledAt == nil || !window.SampledAt.Equal(sample) || window.ResetAt == nil || !window.ResetAt.Equal(reset) {
			t.Fatalf("incorrect result for %g%%: %v", percent, err)
		}
		raw, err := json.Marshal(window)
		if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "seven_day") {
			t.Fatal("response must contain only the five-hour measurement")
		}
	}
}

func TestFiveHourRejectsUnknownOrExpiredMeasurements(t *testing.T) {
	const valid = `{"code":0,"data":{"five_hour":{"utilization":0}}}`
	for name, body := range map[string]string{
		"malformed":        `{"code":`,
		"multiple objects": valid + valid,
		"oversize":         valid + strings.Repeat(" ", 1<<20),
		"error response":   `{"code":1,"message":"private","data":{"five_hour":{"utilization":0}}}`,
		"missing code":     `{"data":{"five_hour":{"utilization":0}}}`,
		"no data":          `{"code":0,"data":null}`,
		"weekly only":      `{"code":0,"data":{"seven_day":{"utilization":17}}}`,
		"missing":          `{"code":0,"data":{"five_hour":{}}}`,
		"null":             `{"code":0,"data":{"five_hour":{"utilization":null}}}`,
		"unknown":          `{"code":0,"data":{"five_hour":{"utilization":0,"utilization_unknown":true}}}`,
		"wrong type":       `{"code":0,"data":{"five_hour":{"utilization":"0"}}}`,
		"negative":         `{"code":0,"data":{"five_hour":{"utilization":-1}}}`,
		"overflow":         `{"code":0,"data":{"five_hour":{"utilization":1e999}}}`,
		"expired":          `{"code":0,"data":{"five_hour":{"utilization":55,"resets_at":"2000-01-01T01:00:00Z"}}}`,
		"bad reset":        `{"code":0,"data":{"five_hour":{"utilization":55,"resets_at":"private"}}}`,
		"bad sample":       `{"code":0,"data":{"updated_at":"private","five_hour":{"utilization":55}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if w, err := readFiveHour(strings.NewReader(body)); err == nil || w != nil || strings.Contains(err.Error(), "private") {
				t.Fatal("invalid response must yield a sanitized error and no usage")
			}
		})
	}
	for _, flag := range []string{`"error":"private"`, `"error_code":"private"`, `"needs_reauth":true`, `"needs_verify":true`, `"is_forbidden":true`, `"is_banned":true`} {
		body := `{"code":0,"data":{` + flag + `,"five_hour":{"utilization":0}}}`
		if w, err := readFiveHour(strings.NewReader(body)); err == nil || w != nil || strings.Contains(err.Error(), "private") {
			t.Errorf("unexpected result for upstream error flag %s", flag)
		}
	}
}

func TestFiveHourRequestScope(t *testing.T) {
	const base = "https://example.invalid"
	const scoped = "adm_sc_test"
	t.Setenv("MAIN_SITE_JWT", "unused-test-token")
	previous := client
	t.Cleanup(func() { client = previous })
	calls, status := 0, http.StatusOK
	client = &http.Client{CheckRedirect: previous.CheckRedirect, Transport: monitorTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodGet || req.Body != nil || req.URL.String() != base+"/api/v1/admin/accounts/70/usage" ||
			req.Header.Get("x-api-key") != scoped || req.Header.Get("Authorization") != "" {
			t.Fatal("unexpected endpoint, query string, body, or credential")
		}
		body := "private"
		if status == http.StatusOK {
			body = `{"code":0,"data":{"five_hour":{"utilization":0}}}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://other.invalid/"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for _, tc := range []struct {
		url, key string
		id       int64
	}{
		{"http://example.invalid", scoped, 70}, {base, "", 70}, {base, "full-test-key", 70},
		{base, scoped, 0}, {base, scoped, -1}, {base + "?force=1", scoped, 70},
	} {
		t.Setenv("MAIN_SITE_URL", tc.url)
		t.Setenv("MAIN_SITE_ADMIN_KEY", tc.key)
		if w, err := QueryFiveHour(context.Background(), tc.id); err == nil || w != nil || calls != 0 {
			t.Fatal("unsupported configuration or invalid ID initiated a request")
		}
	}
	t.Setenv("MAIN_SITE_URL", base)
	t.Setenv("MAIN_SITE_ADMIN_KEY", scoped)
	if w, err := QueryFiveHour(context.Background(), 70); err != nil || w == nil || w.Percent != 0 || calls != 1 {
		t.Fatal("expected a single scoped GET with a real zero measurement")
	}
	for i, code := range []int{302, 401, 403, 404, 429, 500} {
		status = code
		w, err := QueryFiveHour(context.Background(), 70)
		if err == nil || w != nil || strings.Contains(err.Error(), "private") || calls != i+2 {
			t.Errorf("unexpected retry, redirect, or upstream error disclosure for %d", code)
		}
	}
}
