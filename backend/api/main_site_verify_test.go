package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMainSiteInteractiveVerification(t *testing.T) {
	var logins, matrices atomic.Int32
	var expired atomic.Bool
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/admin/groups/all" && r.Header.Get("x-api-key") != "" {
			t.Error("group key sent outside the group endpoint")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/admin/groups/all":
			if r.Header.Get("x-api-key") != "test-group-key" {
				t.Error("missing group key")
			}
			io.WriteString(w, `{"data":[{"id":1,"name":"user-group","rate_multiplier":2},{"id":2,"name":"other-group","rate_multiplier":3}]}`)
		case "GET /api/v1/settings/public":
			io.WriteString(w, `{"code":0,"data":{"turnstile_enabled":true,"turnstile_site_key":"test-site-key"}}`)
		case "POST /api/v1/auth/login":
			logins.Add(1)
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil ||
				body["email"] != "monitor@example.invalid" || body["password"] != "test-password" || r.Header.Get("Authorization") != "" {
				t.Error("unexpected login request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch body["turnstile_token"] {
			case "expired-proof":
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"reason":"TURNSTILE_VERIFICATION_FAILED","message":"test-password expired-proof"}`)
				return
			case "example-proof":
			default:
				t.Error("missing or unexpected browser proof")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"data":{"access_token":"test-user-session","expires_in":3600}}`)
		case "GET /api/v1/channel-monitor-v2/matrix":
			matrices.Add(1)
			if r.Header.Get("Authorization") != "Bearer test-user-session" {
				t.Error("wrong matrix credentials")
			}
			if expired.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			io.WriteString(w, `{"data":{"items":[{"group_id":1,"health":{"overall":"healthy"}}]}}`)
		default:
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer site.Close()
	t.Setenv("MAIN_SITE_URL", site.URL)
	t.Setenv("MAIN_SITE_USERNAME", "monitor@example.invalid")
	t.Setenv("MAIN_SITE_PASSWORD", "test-password")
	t.Setenv("MAIN_SITE_ADMIN_KEY", "test-group-key")
	t.Setenv("MAIN_SITE_JWT", "")

	router := gin.New()
	api := router.Group("/api", func(c *gin.Context) {
		if c.GetHeader("X-Test-Subject") == "admin" {
			c.Set("authSubject", "admin")
		}
	})
	registerMainSiteMonitor(api)
	request := func(method, path, subject, auth, mime, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/main-site/"+path, strings.NewReader(body))
		r.Header.Set("X-Test-Subject", subject)
		r.Header.Set("Authorization", auth)
		r.Header.Set("Content-Type", mime)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		data := rec.Body.String()
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: got %d %v %s, want %d without caching", method, path, rec.Code, rec.Header(), data, want)
		}
		for _, secret := range []string{site.URL, "monitor@example.invalid", "test-password", "test-user-session", "example-proof", "expired-proof", "test-group-key"} {
			if strings.Contains(data, secret) {
				t.Fatalf("sensitive data returned by %s", path)
			}
		}
		return data
	}
	const monitor, auth, mime = "monitor?range=24h", "Bearer test", "application/json"
	const proof = `{"turnstile_token":"example-proof"}`
	anonymous := request("GET", monitor, "", "", "", "", 502)
	for _, private := range []string{"test-site-key", "user-group", "other-group", "rate_groups", "turnstile_site_key"} {
		if strings.Contains(anonymous, private) {
			t.Fatalf("anonymous monitor exposed %s", private)
		}
	}

	pending := request("GET", monitor, "admin", auth, "", "", 200)
	var report struct {
		SiteKey string                   `json:"turnstile_site_key"`
		Groups  []struct{ Name string }  `json:"groups"`
		Rates   []struct{ Rate float64 } `json:"rate_groups"`
	}
	if json.Unmarshal([]byte(pending), &report) != nil || report.SiteKey != "test-site-key" ||
		report.Groups == nil || len(report.Groups) != 0 || len(report.Rates) != 2 || report.Rates[0].Rate != 2 {
		t.Fatalf("expected separate rate list while awaiting verification: %s", pending)
	}

	request("POST", "verify", "", auth, mime, proof, 403)
	request("POST", "verify", "admin", "", mime, proof, 403)
	request("POST", "verify", "admin", auth, "text/plain", proof, 400)
	for _, invalid := range []string{"", "{", "{}", proof + "{}", `{"turnstile_token":"a","url":"fake"}`,
		`{"turnstile_token":"  "}`, `{"turnstile_token":"` + strings.Repeat("a", 2049) + `"}`, proof + strings.Repeat(" ", 8192)} {
		request("POST", "verify", "admin", auth, mime, invalid, 400)
	}
	if logins.Load() != 0 || matrices.Load() != 0 {
		t.Fatal("attempted login or matrix read before verification")
	}

	verified := request("POST", "verify", "admin", auth, mime, proof, 200)
	var result map[string]any
	if json.Unmarshal([]byte(verified), &result) != nil || len(result) != 1 || result["ok"] != true {
		t.Fatalf("unexpected verification result: %s", verified)
	}
	for range 2 {
		active := request("GET", monitor, "admin", auth, "", "", 200)
		if !strings.Contains(active, "user-group") || strings.Contains(active, "other-group") ||
			strings.Contains(active, "rate_groups") || strings.Contains(active, "turnstile_site_key") {
			t.Fatalf("expected user-scoped groups after verification: %s", active)
		}
	}
	if logins.Load() != 1 || matrices.Load() != 2 {
		t.Fatal("monitor must reuse the verified session")
	}
	expired.Store(true)
	for range 2 {
		next := request("GET", monitor, "admin", auth, "", "", 200)
		if next != pending || logins.Load() != 1 || matrices.Load() != 3 {
			t.Fatal("expired session must prompt again without replaying the proof")
		}
	}
	rejected := request("POST", "verify", "admin", auth, mime, `{"turnstile_token":"expired-proof"}`, 502)
	if !strings.Contains(rejected, `"code":"verification_failed"`) || logins.Load() != 2 {
		t.Fatal("rejected proof must report only its safe error category")
	}
	if request("GET", monitor, "admin", auth, "", "", 200) != pending || logins.Load() != 2 {
		t.Fatal("failed verification must keep the rate list and wait for user action")
	}
}
