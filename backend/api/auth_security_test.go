package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-hub/backend/auth"
	"github.com/bejix/upstream-hub/backend/config"
	"github.com/bejix/upstream-hub/backend/crypto"
	"github.com/bejix/upstream-hub/backend/runtimeconfig"
	"github.com/bejix/upstream-hub/backend/scheduler"
	"github.com/bejix/upstream-hub/backend/storage"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
)

func TestAdminSecurityAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	path := filepath.Join(dir, "hub.yaml")
	db, err := storage.Open(storage.DBConfig{Path: filepath.Join(dir, "hub.db")})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.NewCipher("test-only-cipher")
	if err != nil {
		t.Fatal(err)
	}
	security, err := auth.NewSecurity(db, cipher)
	if err != nil {
		t.Fatal(err)
	}
	admin := config.AuthConfig{Enabled: true, Username: "admin", Password: "test-only-password", TokenSecret: "test-only-signing", SessionTTLHours: 1}
	cfg := &config.Config{Auth: admin, App: config.AppConfig{Title: "test"}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	service, err := auth.New(admin.Username, admin.Password, admin.TokenSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Existing signed sessions remain valid until enrollment.
	legacy, _, err := service.Login(admin.Username, admin.Password)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	manager := runtimeconfig.New(path, "test-only-cipher", log, nil, nil, service, nil, cfg.Proxy, cfg.Upstream,
		func(c config.SchedulerConfig, p config.ProxyConfig) *scheduler.Scheduler {
			sch := scheduler.New(config.SchedulerConfig{}, nil, nil, nil, nil, nil, nil, nil, p, log)
			t.Cleanup(sch.Stop)
			return sch
		})
	if err := manager.InitSecurity(security); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	deps := &Deps{Runtime: manager}
	group := router.Group("/api", manager.AuthMiddleware())
	registerAuth(group, deps)
	registerSettings(group, deps)

	request := func(method, path, token string, body any, want int) map[string]any {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/"+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "192.0.2.42")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s returned %d, expected %d", method, path, rec.Code, want)
		}
		if want == 200 && (strings.HasPrefix(path, "auth/2fa") || path == "auth/login") && rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("sensitive response can be cached")
		}
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if want >= 400 && envelope.Data != nil {
			t.Fatal("unexpected error payload")
		}
		return envelope.Data
	}
	login := func(code string, want int) map[string]any {
		t.Helper()
		return request("POST", "auth/login", "", loginInput{Username: admin.Username, Password: admin.Password, Code: code}, want)
	}
	pw := gin.H{"password": admin.Password}
	request("GET", "auth/2fa", "", nil, 401)
	request("POST", "auth/2fa/setup", "", pw, 401)
	request("GET", "auth/me", legacy, nil, 200)
	token := login("", 200)["token"].(string)
	data := request("GET", "settings/config", token, nil, 200)["config"].(map[string]any)
	blank := data["auth"].(map[string]any)
	if blank["password"] != "" || blank["tokenSecret"] != "" {
		t.Fatal("settings returned credentials")
	}
	request("PUT", "settings/config", token, data, 200)
	saved, err := config.LoadFile(path)
	if err != nil || saved.Auth != admin {
		t.Fatal("saving a redacted config changed credentials")
	}
	request("POST", "auth/2fa/setup", token, gin.H{"password": "wrong"}, 400)
	setup := request("POST", "auth/2fa/setup", token, pw, 200)
	secret := setup["secret"].(string)
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pw["code"] = code
	enrollment := request("POST", "auth/2fa/enable", token, pw, 200)
	current := enrollment["token"].(string)
	codes := enrollment["recovery_codes"].([]any)
	if len(codes) != 8 {
		t.Fatal("expected eight recovery codes")
	}
	request("GET", "auth/me", legacy, nil, 401)
	request("GET", "auth/me", token, nil, 401)
	request("GET", "auth/me", current, nil, 200)
	boot := admin
	boot.Enabled = false
	restarted, err := runtimeconfig.StartupAuth(boot, "test-only-cipher", security)
	if err != nil || restarted == nil || security.Bind(restarted) != nil {
		t.Fatal("disabled Compose default overrode enrollment at restart")
	}
	if _, _, err := restarted.Login(admin.Username, admin.Password); err != auth.ErrSecondFactor {
		t.Fatal("restarted service did not require a second factor")
	}
	boot.Password = ""
	if _, err := runtimeconfig.StartupAuth(boot, "test-only-cipher", security); err == nil {
		t.Fatal("missing credentials on restart must fail closed")
	}
	request("POST", "auth/2fa/disable", "", pw, 401)
	request("POST", "auth/2fa/disable", token, pw, 401)
	request("POST", "settings/apply", current, nil, 200)
	if manager.CurrentAuth() == service {
		t.Fatal("auth service was not reloaded")
	}
	challenge := login("", 200)
	if challenge["requires_2fa"] != true || len(challenge) != 1 {
		t.Fatal("first login step returned more than a challenge")
	}
	login("invalid", 400)
	recovered := login(codes[0].(string), 200)["token"].(string)
	login(codes[0].(string), 400)
	status := request("GET", "auth/2fa", recovered, nil, 200)
	if status["enabled"] != true || status["remaining"] != float64(7) {
		t.Fatal("factor state was not preserved")
	}
	raw, _ := json.Marshal(status)
	for _, s := range []string{secret, admin.Password, admin.TokenSecret, codes[0].(string), "192.0.2.42"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatal("security status exposed credentials or accepted untrusted IP")
		}
	}
	blank["enabled"] = false
	request("PUT", "settings/config", recovered, data, 400)
	saved, err = config.LoadFile(path)
	if err != nil || !saved.Auth.Enabled {
		t.Fatal("unsafe settings were written")
	}
	saved.Auth.Enabled = false
	if err := config.Save(path, saved); err != nil {
		t.Fatal(err)
	}
	request("POST", "settings/apply", recovered, nil, 400)
	request("GET", "auth/me", "", nil, http.StatusUnauthorized)
	pw["code"] = codes[1]
	disabled := request("POST", "auth/2fa/disable", recovered, pw, 200)
	request("GET", "auth/me", recovered, nil, 401)
	request("GET", "auth/me", disabled["token"].(string), nil, 200)
	active := login("", 200)["token"].(string)
	for range 5 {
		request("POST", "auth/login", "", gin.H{"username": "admin", "password": "wrong"}, 401)
	}
	login("", 429)
	request("POST", "settings/apply", active, nil, 200)
	request("GET", "auth/2fa", "", nil, 403)
	request("POST", "auth/2fa/setup", "", pw, 403)
}
