package tgquery

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type flowTransport func(*http.Request) (*http.Response, error)

func (f flowTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDailyFlow(t *testing.T) {
	t.Setenv("MAIN_SITE_URL", "https://main.example")
	t.Setenv("MAIN_SITE_ADMIN_KEY", "test-key")
	previous := flowClient
	t.Cleanup(func() { flowClient = previous })
	for _, deny := range []bool{false, true} {
		flowClient = &http.Client{Transport: flowTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("x-api-key") != "test-key" || r.Method != "GET" {
				t.Fatal("wrong credentials or method")
			}
			code := 200
			var body string
			switch r.URL.Path {
			case "/api/v1/admin/usage/stats":
				if r.URL.Query().Get("start_date") != "2026-12-04" || r.URL.Query().Get("end_date") != "2026-12-04" || r.URL.Query().Get("timezone") != "Asia/Shanghai" {
					t.Fatal(r.URL.Query())
				}
				body = `{"code":0,"data":{"total_actual_cost":0.1234,"total_cost":9}}`
				if deny {
					code = 403
				}
			case "/api/v1/admin/payment/orders":
				if r.URL.Query().Get("order_type") != "balance" {
					t.Fatal(r.URL.Query())
				}
				page := r.URL.Query().Get("page")
				orders := map[string]string{
					"1": `{"id":1,"order_type":"balance","pay_amount":2.15,"currency":"CNY","amount":999,"paid_at":"2026-12-03T16:00:00Z"},{"id":2,"order_type":"balance","status":"PENDING"}`,
					"2": `{"id":3,"order_type":"balance","pay_amount":1.01,"currency":"CNY","paid_at":"2026-12-03T16:01:00Z"},{"id":4,"order_type":"balance","pay_amount":5,"currency":"USD","paid_at":"2026-12-03T15:59:59Z"}`,
				}
				body = fmt.Sprintf(`{"code":0,"data":{"items":[%s],"total":4,"page":%s,"page_size":2}}`, orders[page], page)
			default:
				t.Fatal(r.URL.Path)
			}
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		result := dailyFlow(context.Background(), time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC))
		if !strings.Contains(result, "CNY 3.16") || (!deny && !strings.Contains(result, "0.1234 USD")) || (deny && !strings.Contains(result, "usage.read")) {
			t.Fatal(result)
		}
	}
}
