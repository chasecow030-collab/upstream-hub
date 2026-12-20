package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-hub/backend/mainsite"
	"github.com/gin-gonic/gin"
)

// Exercise the registered Hub routes without opening a socket. Every outbound
// request must match the compact list or the explicitly selected account.
func TestFiveHourRequiresConfirmedListedAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const base = "https://example.invalid"
	const key = "adm_sc_test"
	const list = "/api/main-site/accounts"
	const path = list + "/70/five-hour"
	const bearer = "Bearer local-test-session"
	const confirm = `{"confirm":true}`
	t.Setenv("MAIN_SITE_URL", base)
	t.Setenv("MAIN_SITE_ADMIN_KEY", key)
	t.Setenv("MAIN_SITE_JWT", "unused-test-token")
	listCalls, usageCalls := 0, 0
	listBody := `{"code":0,"data":{"page":1,"total":3,"items":[
		{"id":70,"type":"oauth","platform":"openai","status":"active","schedulable":true,"rate_limit_reset_at":"2099-12-21T09:00:00Z","extra":{"codex_7d_used_percent":17}},
		{"id":71,"type":"apikey","platform":"openai","status":"active","schedulable":true},
		{"id":72,"type":"oauth","platform":"anthropic","status":"active","schedulable":true}
	]}}`
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = releaseTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.Body != nil || req.Header.Get("Authorization") != "" || req.Header.Get("x-api-key") != key {
			t.Fatal("unexpected method, request body, or credential")
		}
		var response string
		switch req.URL.String() {
		case base + "/api/v1/admin/accounts?lite=1&page=1&page_size=100&sort_by=id&sort_order=asc":
			listCalls++
			response = listBody
		case base + "/api/v1/admin/accounts/70/usage":
			usageCalls++
			response = `{"code":0,"data":{"five_hour":{"utilization":0},"seven_day":{"utilization":99},"private":"secret"}}`
		default:
			t.Fatal("request outside the allowed URL set")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	router := gin.New()
	authenticated := true
	router.Use(func(c *gin.Context) {
		if authenticated {
			c.Set("authSubject", "test-admin")
		}
		c.Next()
	})
	Register(router, &Deps{})
	request := func(method, url, auth, contentType, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, url, rec.Code, want)
		}
		if want != 404 && rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("account data must not be cached")
		}
		out := rec.Body.String()
		if strings.Contains(out, "secret") || strings.Contains(out, key) {
			t.Fatal("private field in Hub response")
		}
		return out
	}
	post := func(id, body string, want int) string {
		t.Helper()
		return request("POST", list+"/"+id+"/five-hour", bearer, "application/json", body, want)
	}
	post("70", confirm, 403)
	authenticated = false
	anon := request("GET", list, "", "", "", 200)
	if strings.Contains(anon, "canQueryFiveHour") || strings.Contains(anon, "quotas") {
		t.Fatal("anonymous list leaked account details")
	}
	authenticated = true
	post("70", confirm, 403)
	var snapshot mainsite.AccountSnapshot
	out := request("GET", list, bearer, "", "", 200)
	if json.Unmarshal([]byte(out), &snapshot) != nil || len(snapshot.Items) != 3 ||
		!snapshot.Items[0].CanQueryFiveHour || snapshot.Items[1].CanQueryFiveHour || snapshot.Items[2].CanQueryFiveHour ||
		snapshot.Items[0].State != "limited" || snapshot.Quotas[70].FiveHour != nil ||
		snapshot.Quotas[70].SevenDay == nil || snapshot.Quotas[70].SevenDay.Percent != 17 {
		t.Fatal("weekly-only snapshots must preserve the limit and authorize only eligible accounts")
	}
	request("GET", "/api/main-site/account-quotas", bearer, "", "", 200)
	if listCalls != 3 || usageCalls != 0 {
		t.Fatal("ordinary refresh must use only the account list")
	}

	authenticated = false
	post("70", confirm, 403)
	authenticated = true
	request("POST", path, "", "application/json", confirm, 403)
	request("POST", path, "Basic fake", "application/json", confirm, 403)
	request("GET", path, bearer, "application/json", confirm, 404)
	request("POST", path, bearer, "text/plain", confirm, 400)
	for _, body := range []string{"", `{}`, `{"confirm":false}`, `{"confirm":"true"}`, `{"confirm":`, confirm + confirm, confirm + strings.Repeat(" ", 1024)} {
		post("70", body, 400)
	}
	for _, id := range []string{"0", "-1", "+70", "070", "abc", "999999999999999999999999999"} {
		post(id, confirm, 400)
	}
	for _, id := range []string{"71", "72", "73"} {
		post(id, confirm, 403)
	}
	if listCalls != 3 || usageCalls != 0 {
		t.Fatal("rejected requests contacted the upstream")
	}

	out = post("70", confirm, 200)
	if out != `{"data":{"percent":0}}` || usageCalls != 1 || listCalls != 3 {
		t.Fatal("one confirmed query must return only the selected 5h measurement")
	}
	post("70", confirm, 429)
	request("GET", list, bearer, "", "", 200)
	post("70", confirm, 429)
	listBody = `{"code":0,"data":{"page":1,"total":0,"items":[]}}`
	request("GET", list, bearer, "", "", 200)
	post("70", confirm, 403)
	if usageCalls != 1 || listCalls != 5 {
		t.Fatal("refresh reset a cooldown or queried absent accounts")
	}
}

func TestFiveHourListExpiryAndConcurrentReservations(t *testing.T) {
	var q fiveHourQueries
	q.update([]mainsite.AccountItem{{ID: 70, CanQueryFiveHour: true}, {ID: 76, CanQueryFiveHour: true}})
	start := make(chan struct{})
	result := make(chan int, 2)
	for range 2 {
		go func() { <-start; result <- q.reserve(70) }()
	}
	close(start)
	a, b := <-result, <-result
	if !(a == 200 && b == 429 || a == 429 && b == 200) {
		t.Fatalf("expected one reservation, got %d and %d", a, b)
	}
	if q.reserve(76) != 200 {
		t.Fatal("different eligible account should have an independent cooldown")
	}
	q.eligible[70] = time.Now().Add(-16 * time.Second)
	if q.reserve(70) != 200 {
		t.Fatal("expired cooldown still blocked a listed account")
	}
	q.expires = time.Now().Add(-time.Second)
	if q.reserve(70) != 403 {
		t.Fatal("expired eligibility must require another list refresh")
	}
}
