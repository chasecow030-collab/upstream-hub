package mainsite

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func resetUserSession(t *testing.T) {
	t.Helper()
	clear := func() {
		userSession.Lock()
		defer userSession.Unlock()
		userSession.token = ""
		userSession.identity = [32]byte{}
		userSession.expires = time.Time{}
	}
	clear()
	t.Cleanup(clear)
}

func loginTransport(t *testing.T, handle monitorTransport) {
	t.Helper()
	resetUserSession(t)
	previous := client
	t.Cleanup(func() { client = previous })
	client = &http.Client{Transport: monitorTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v1/settings/public" {
			return jsonResponse(200, `{"data":{"turnstile_enabled":false}}`)
		}
		return handle(r)
	}), Timeout: time.Second,
		CheckRedirect: previous.CheckRedirect}
}

func jsonResponse(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestPasswordLoginAndExpiredSessionRecovery(t *testing.T) {
	var logins, reads int
	loginTransport(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			logins++
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["email"] != "user@example.invalid" || body["password"] != " spaced-password " {
				t.Fatal("login must send the configured email and preserve password whitespace")
			}
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "" {
				t.Fatal("login method or headers are incorrect")
			}
			return jsonResponse(200, fmt.Sprintf(`{"code":0,"data":{"access_token":"session-%d","expires_in":3600}}`, logins))
		case "/api/v1/channel-monitor-v2/matrix":
			reads++
			if r.Header.Get("x-api-key") != "" || r.URL.Query().Get("range") != "24h" {
				t.Fatal("matrix must use the ordinary user's session")
			}
			if reads > 1 && r.Header.Get("Authorization") == "Bearer session-1" {
				return jsonResponse(401, `{"code":"TOKEN_EXPIRED","message":"Token has expired"}`)
			}
			return jsonResponse(200, `{"data":{"items":[{"group_id":1}]}}`)
		default:
			t.Fatalf("unexpected request: %s", r.URL.Path)
			return nil, nil
		}
	})
	for i := 0; i < 3; i++ {
		rows, err := readUserMatrix(context.Background(), "https://example.invalid", "user@example.invalid", " spaced-password ", "24h")
		if err != nil || len(rows) != 1 {
			t.Fatalf("read %d: rows=%v error=%v", i, rows, err)
		}
	}
	if logins != 2 || reads != 4 {
		t.Fatalf("logins=%d reads=%d; want one initial login, one renewal, and one retry", logins, reads)
	}
}

func TestSessionCacheExpiryAndCredentialChanges(t *testing.T) {
	logins := 0
	loginTransport(t, func(r *http.Request) (*http.Response, error) {
		logins++
		return jsonResponse(200, fmt.Sprintf(`{"data":{"access_token":"session-%d","expires_in":3600}}`, logins))
	})
	get := func(base, username, password string) string {
		t.Helper()
		token, err := sessionToken(context.Background(), base, username, password, "")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	base := "https://example.invalid"
	first := get(base, "one", "password")
	if get(base, "one", "password") != first || logins != 1 {
		t.Fatal("valid session was not cached")
	}
	userSession.Lock()
	userSession.expires = time.Now().Add(-time.Second)
	userSession.Unlock()
	if get(base, "one", "password") == first {
		t.Fatal("expired session was reused")
	}
	get(base, "one", "new-password")
	get(base, "two", "new-password")
	get("https://other.invalid", "two", "new-password")
	if logins != 5 {
		t.Fatalf("credential or host changes did not invalidate the cache: %d", logins)
	}
}

func TestConcurrentReadersShareLoginAndRenewal(t *testing.T) {
	var logins atomic.Int32
	loginTransport(t, func(r *http.Request) (*http.Response, error) {
		n := logins.Add(1)
		return jsonResponse(200, fmt.Sprintf(`{"data":{"access_token":"session-%d","expires_in":3600}}`, n))
	})
	for round, rejected := range []string{"", "session-1"} {
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				token, err := sessionToken(context.Background(), "https://example.invalid", "user", "password", rejected)
				if err != nil || token != fmt.Sprintf("session-%d", round+1) {
					t.Errorf("unexpected concurrent session: %q, %v", token, err)
				}
			}()
		}
		wg.Wait()
		if logins.Load() != int32(round+1) {
			t.Fatal("concurrent reads triggered duplicate logins")
		}
	}
}

func TestMatrixRetryIsBoundedAndDoesNotElevatePrivileges(t *testing.T) {
	for _, status := range []int{401, 403, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			logins, reads := 0, 0
			loginTransport(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/v1/auth/login" {
					logins++
					return jsonResponse(200, `{"data":{"access_token":"secret-session","expires_in":3600}}`)
				}
				if r.URL.Path != "/api/v1/channel-monitor-v2/matrix" || r.Header.Get("x-api-key") != "" {
					t.Fatal("unexpected privileged fallback")
				}
				reads++
				return jsonResponse(status, `{"message":"bad secret-password secret-session"}`)
			})
			rows, err := readUserMatrix(context.Background(), "https://example.invalid", "user", "secret-password", "7d")
			if err == nil || len(rows) != 0 || strings.Contains(err.Error(), "secret-password") || strings.Contains(err.Error(), "secret-session") {
				t.Fatalf("unsafe failure: %v", err)
			}
			want := 1
			if status == 401 {
				want = 2
			}
			if logins != want || reads != want {
				t.Fatalf("logins=%d reads=%d want=%d", logins, reads, want)
			}
		})
	}
}

func TestLoginFailuresDoNotLeakCredentialsOrFetchMatrix(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"wrong password", 401, `{"message":"secret-password"}`},
		{"verification", 400, `{"reason":"TURNSTILE_VERIFICATION_FAILED","message":"secret-password"}`},
		{"invalid request", 400, `{"reason":"BAD_REQUEST","message":"secret-password"}`},
		{"rate limited", 429, `{"message":"secret-password"}`},
		{"redirect", 302, ""},
		{"invalid JSON", 200, "secret-password"},
		{"application error", 200, `{"code":1,"message":"secret-password"}`},
		{"missing token", 200, `{"code":0,"data":{}}`},
		{"two factor", 200, `{"code":0,"data":{"requires_2fa":true}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			loginTransport(t, func(r *http.Request) (*http.Response, error) {
				requests++
				if r.URL.Path != "/api/v1/auth/login" {
					t.Fatal("matrix fetched after failed login")
				}
				return jsonResponse(tc.status, tc.body)
			})
			_, err := readUserMatrix(context.Background(), "https://example.invalid", "user", "secret-password", "24h")
			if err == nil || strings.Contains(err.Error(), "secret-password") || requests != 1 {
				t.Fatalf("unsafe failure: %v, requests=%d", err, requests)
			}
		})
	}
}

func TestLegacyJWTRequiresCredentialsAndCannotFallBackToAdmin(t *testing.T) {
	t.Setenv("MAIN_SITE_URL", "https://example.invalid")
	t.Setenv("MAIN_SITE_ADMIN_KEY", "group-key")
	t.Setenv("MAIN_SITE_USER_JWT", "expired-token")
	t.Setenv("MAIN_SITE_USERNAME", "user")
	t.Setenv("MAIN_SITE_PASSWORD", "")
	loginTransport(t, func(r *http.Request) (*http.Response, error) {
		t.Fatal("must not use legacy tokens or admin fallback")
		return nil, nil
	})
	_, err := Load(context.Background(), "24h")
	if err == nil || !strings.Contains(err.Error(), "MAIN_SITE_PASSWORD") {
		t.Fatalf("missing migration guidance: %v", err)
	}
}
