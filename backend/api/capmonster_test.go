package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-hub/backend/captcha"
	"github.com/bejix/upstream-hub/backend/channel"
	"github.com/bejix/upstream-hub/backend/config"
	"github.com/bejix/upstream-hub/backend/crypto"
	"github.com/bejix/upstream-hub/backend/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func openCaptchaTestDB(t *testing.T, path string) (*gorm.DB, func()) {
	t.Helper()
	db, err := storage.Open(storage.DBConfig{Driver: storage.DBDriverSQLite, Path: path})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db handle: %v", err)
	}
	return db, func() { _ = sqlDB.Close() }
}

func newCaptchaTestRouter(captchas *storage.Captchas, cipher *crypto.Cipher) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api")
	registerCaptchas(api, &Deps{Captchas: captchas, Cipher: cipher})
	return r
}

func doTestJSON(r http.Handler, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func assertNoSecret(t *testing.T, label, body string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if secret != "" && strings.Contains(body, secret) {
			t.Fatalf("%s leaked secret %q: %s", label, secret, body)
		}
	}
}

func assertDBFilesNoPlaintext(t *testing.T, dbPath string, secrets ...string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		data, err := os.ReadFile(dbPath + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatalf("read db file %s: %v", dbPath+suffix, err)
		}
		for _, secret := range secrets {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatalf("database file %s contains plaintext key", dbPath+suffix)
			}
		}
	}
}

type captchaItem struct {
	ID           uint     `json:"id"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Endpoint     string   `json:"endpoint"`
	Extra        string   `json:"extra"`
	Enabled      bool     `json:"enabled"`
	ProxyEnabled bool     `json:"proxy_enabled"`
	LastBalance  *float64 `json:"last_balance"`
	BalanceUnit  string   `json:"balance_unit"`
	BalanceAt    *string  `json:"balance_at"`
	BalanceError string   `json:"balance_error"`
}

type captchaResp struct {
	Data  captchaItem `json:"data"`
	Error string      `json:"error"`
}

type captchaListResp struct {
	Data []captchaItem `json:"data"`
}

func TestCapMonsterKeyLifecyclePersistsEncryptedSecrets(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "capmonster.db")
	secret1 := "fake-capmonster-key-ALPHA-0001"
	secret2 := "fake-capmonster-key-BRAVO-0002"
	cipher, err := crypto.NewCipher("unit-test-app-secret-only")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	db, closeDB := openCaptchaTestDB(t, dbPath)
	captchas := storage.NewCaptchas(db)
	r := newCaptchaTestRouter(captchas, cipher)

	createBody := fmt.Sprintf(`{"name":"  CapMonster Cloud 测试  ","type":"capmonster","api_key":%q,"enabled":true,"proxy_enabled":true,"endpoint":"https://api.capmonster.test","extra":"{\"x\":1}"}`, secret1)
	rec := doTestJSON(r, http.MethodPost, "/api/captcha-configs", createBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}
	assertNoSecret(t, "create response", rec.Body.String(), secret1)
	var created captchaResp
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.Data.ID == 0 || created.Data.Name != "CapMonster Cloud 测试" || created.Data.Type != "capmonster" {
		t.Fatalf("created = %#v", created.Data)
	}
	if !created.Data.Enabled || !created.Data.ProxyEnabled || created.Data.Endpoint != "https://api.capmonster.test" || created.Data.Extra != `{"x":1}` {
		t.Fatalf("normal provider fields were not preserved: %#v", created.Data)
	}

	cfg, err := captchas.FindByID(created.Data.ID)
	if err != nil {
		t.Fatalf("find created: %v", err)
	}
	if cfg.APIKeyCipher == "" || cfg.APIKeyCipher == secret1 || strings.Contains(cfg.APIKeyCipher, secret1) {
		t.Fatalf("stored key is not encrypted: %q", cfg.APIKeyCipher)
	}
	if got, err := cipher.Decrypt(cfg.APIKeyCipher); err != nil || got != secret1 {
		t.Fatalf("decrypt stored key = %q, %v", got, err)
	}
	if !cfg.Enabled || !cfg.ProxyEnabled || cfg.Endpoint != "https://api.capmonster.test" || cfg.Extra != `{"x":1}` {
		t.Fatalf("stored provider fields = %#v", cfg)
	}
	cipher1 := cfg.APIKeyCipher

	rec = doTestJSON(r, http.MethodGet, "/api/captcha-configs", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d body = %s", rec.Code, rec.Body.String())
	}
	assertNoSecret(t, "list response", rec.Body.String(), secret1, cipher1, `"api_key"`)

	// 留空编辑只改其他字段，保留原密钥。
	updateEmpty := `{"name":"CapMonster Cloud 改名","type":"capmonster","api_key":"","enabled":true,"proxy_enabled":true,"endpoint":"https://api2.capmonster.test","extra":""}`
	rec = doTestJSON(r, http.MethodPut, fmt.Sprintf("/api/captcha-configs/%d", created.Data.ID), updateEmpty)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty edit status = %d body = %s", rec.Code, rec.Body.String())
	}
	assertNoSecret(t, "empty edit response", rec.Body.String(), secret1, cipher1)
	cfg, _ = captchas.FindByID(created.Data.ID)
	if cfg.Name != "CapMonster Cloud 改名" || cfg.APIKeyCipher != cipher1 || cfg.Endpoint != "https://api2.capmonster.test" {
		t.Fatalf("empty edit result = %#v", cfg)
	}
	if !cfg.Enabled || !cfg.ProxyEnabled {
		t.Fatalf("empty edit did not preserve toggles: %#v", cfg)
	}

	// 仅空白也视为留空，保留原密钥。
	rec = doTestJSON(r, http.MethodPut, fmt.Sprintf("/api/captcha-configs/%d", created.Data.ID), `{"name":"CapMonster Cloud 改名","type":"capmonster","api_key":"   ","enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("blank edit status = %d body = %s", rec.Code, rec.Body.String())
	}
	cfg, _ = captchas.FindByID(created.Data.ID)
	if cfg.APIKeyCipher != cipher1 {
		t.Fatalf("blank edit changed ciphertext")
	}

	// 输入新密钥则替换，并验证禁用状态也能保存给普通 provider。
	replaceBody := fmt.Sprintf(`{"name":"CapMonster Cloud 改名","type":"capmonster","api_key":%q,"enabled":false}`, secret2)
	rec = doTestJSON(r, http.MethodPut, fmt.Sprintf("/api/captcha-configs/%d", created.Data.ID), replaceBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace status = %d body = %s", rec.Code, rec.Body.String())
	}
	assertNoSecret(t, "replace response", rec.Body.String(), secret2)
	cfg, _ = captchas.FindByID(created.Data.ID)
	if cfg.APIKeyCipher == cipher1 || cfg.APIKeyCipher == "" {
		t.Fatalf("replace did not rotate ciphertext")
	}
	assertNoSecret(t, "replace response cipher", rec.Body.String(), cfg.APIKeyCipher)
	if got, err := cipher.Decrypt(cfg.APIKeyCipher); err != nil || got != secret2 {
		t.Fatalf("decrypt replaced key = %q, %v", got, err)
	}
	if cfg.Enabled {
		t.Fatalf("disabled update did not persist enabled=false")
	}
	cipher2 := cfg.APIKeyCipher

	// 关闭数据库后重新打开，模拟进程重启后从磁盘读取配置。
	closeDB()
	db, closeDB = openCaptchaTestDB(t, dbPath)
	captchas = storage.NewCaptchas(db)
	r = newCaptchaTestRouter(captchas, cipher)

	rec = doTestJSON(r, http.MethodGet, "/api/captcha-configs", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list after restart status = %d body = %s", rec.Code, rec.Body.String())
	}
	assertNoSecret(t, "list after restart", rec.Body.String(), secret1, secret2, cipher1, cipher2, `"api_key"`)
	var listed captchaListResp
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Data) != 1 || listed.Data[0].Name != "CapMonster Cloud 改名" || listed.Data[0].Type != "capmonster" || listed.Data[0].Enabled {
		t.Fatalf("list after restart = %#v", listed.Data)
	}
	cfg, err = captchas.FindByID(created.Data.ID)
	if err != nil {
		t.Fatalf("find after restart: %v", err)
	}
	if got, err := cipher.Decrypt(cfg.APIKeyCipher); err != nil || got != secret2 {
		t.Fatalf("decrypt after restart = %q, %v", got, err)
	}

	// 删除后刷新（并再次重开数据库）不再出现。
	rec = doTestJSON(r, http.MethodDelete, fmt.Sprintf("/api/captcha-configs/%d", created.Data.ID), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body = %s", rec.Code, rec.Body.String())
	}
	closeDB()
	db, closeDB = openCaptchaTestDB(t, dbPath)
	captchas = storage.NewCaptchas(db)
	r = newCaptchaTestRouter(captchas, cipher)
	rec = doTestJSON(r, http.MethodGet, "/api/captcha-configs", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list after delete status = %d body = %s", rec.Code, rec.Body.String())
	}
	var afterDelete captchaListResp
	if err := json.Unmarshal(rec.Body.Bytes(), &afterDelete); err != nil {
		t.Fatalf("decode list after delete: %v", err)
	}
	if len(afterDelete.Data) != 0 {
		t.Fatalf("deleted config still listed: %#v", afterDelete.Data)
	}
	closeDB()
	assertDBFilesNoPlaintext(t, dbPath, secret1, secret2)
}

func TestCapMonsterCloudSolvesTurnstileBalanceAndBindsChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const (
		apiKey     = "fake-capmonster-integration-key"
		taskIDJSON = "7654321"
		siteKey    = "0xFAKE-turnstile-site-key"
		pageURL    = "https://upstream.invalid/login"
		token      = "fake-turnstile-token-from-capmonster"
	)
	var balanceCalls, createCalls, resultCalls int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
			http.Error(w, "bad method", http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/createTask":
			atomic.AddInt32(&createCalls, 1)
			var body struct {
				ClientKey string         `json:"clientKey"`
				Task      map[string]any `json:"task"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode createTask: %v", err)
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			if body.ClientKey != apiKey {
				t.Errorf("createTask clientKey = %q", body.ClientKey)
			}
			if body.Task["type"] != "TurnstileTask" || body.Task["websiteURL"] != pageURL || body.Task["websiteKey"] != siteKey {
				t.Errorf("createTask task = %#v", body.Task)
			}
			if _, ok := body.Task["proxyType"]; ok {
				t.Errorf("expected CapMonster built-in proxy (no proxyType), got %#v", body.Task)
			}
			_, _ = fmt.Fprint(w, `{"errorId":0,"taskId":7654321}`)
		case "/getTaskResult":
			n := atomic.AddInt32(&resultCalls, 1)
			var body struct {
				ClientKey string          `json:"clientKey"`
				TaskID    json.RawMessage `json:"taskId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode getTaskResult: %v", err)
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			if body.ClientKey != apiKey || strings.TrimSpace(string(body.TaskID)) != taskIDJSON {
				t.Errorf("getTaskResult clientKey=%q taskId=%s", body.ClientKey, string(body.TaskID))
			}
			if n == 1 {
				_, _ = fmt.Fprint(w, `{"errorId":0,"status":"processing"}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"errorId":0,"status":"ready","solution":{"token":%q}}`, token)
		case "/getBalance":
			atomic.AddInt32(&balanceCalls, 1)
			var body struct {
				ClientKey string `json:"clientKey"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode getBalance: %v", err)
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			if body.ClientKey != apiKey {
				t.Errorf("getBalance clientKey = %q", body.ClientKey)
			}
			_, _ = fmt.Fprint(w, `{"errorId":0,"balance":12.3456}`)
		default:
			t.Errorf("unexpected CapMonster path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	db, closeDB := openCaptchaTestDB(t, filepath.Join(t.TempDir(), "integration.db"))
	t.Cleanup(closeDB)
	cipher, err := crypto.NewCipher("unit-test-integration-secret")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	captchas := storage.NewCaptchas(db)
	channels := storage.NewChannels(db)
	svc := channel.NewService(
		channels,
		storage.NewAuthSessions(db),
		captchas,
		storage.NewRates(db),
		storage.NewMonitorLogs(db),
		cipher,
	)
	r := gin.New()
	api := r.Group("/api")
	registerCaptchas(api, &Deps{Captchas: captchas, Cipher: cipher})
	registerChannels(api, &Deps{Channels: channels, Captchas: captchas, ChannelSvc: svc, Cipher: cipher})

	// 必须填写 Key；未知类型拒绝。
	rec := doTestJSON(r, http.MethodPost, "/api/captcha-configs", `{"name":"missing-key","type":"capmonster"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing key status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec = doTestJSON(r, http.MethodPost, "/api/captcha-configs", `{"name":"bad-type","type":"capmonster-typo","api_key":"fake"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown type status = %d body = %s", rec.Code, rec.Body.String())
	}

	createBody := fmt.Sprintf(`{"name":"capmonster-solve","type":"capmonster","api_key":%q,"enabled":true,"endpoint":%q}`, apiKey, srv.URL)
	rec = doTestJSON(r, http.MethodPost, "/api/captcha-configs", createBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("create capmonster status = %d body = %s", rec.Code, rec.Body.String())
	}
	assertNoSecret(t, "integration create response", rec.Body.String(), apiKey)
	var created captchaResp
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	capID := created.Data.ID
	cfg, _ := captchas.FindByID(capID)
	if !cfg.Enabled {
		t.Fatalf("capmonster should be enabled: %#v", cfg)
	}

	// 手动刷新余额。
	rec = doTestJSON(r, http.MethodPost, fmt.Sprintf("/api/captcha-configs/%d/refresh-balance", capID), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh capmonster balance status = %d body = %s", rec.Code, rec.Body.String())
	}
	assertNoSecret(t, "refresh balance response", rec.Body.String(), apiKey, cfg.APIKeyCipher)
	var refreshed captchaResp
	if err := json.Unmarshal(rec.Body.Bytes(), &refreshed); err != nil {
		t.Fatalf("decode refresh balance: %v", err)
	}
	if refreshed.Data.LastBalance == nil || *refreshed.Data.LastBalance < 12.3455 || *refreshed.Data.LastBalance > 12.3457 || refreshed.Data.BalanceUnit != "usd" || refreshed.Data.BalanceError != "" {
		t.Fatalf("refreshed balance = %#v", refreshed.Data)
	}
	if atomic.LoadInt32(&balanceCalls) != 1 {
		t.Fatalf("manual balance calls = %d, want 1", balanceCalls)
	}

	// 定时余额刷新也会包含 CapMonster。
	results, err := captcha.RefreshAllBalancesWithProxy(context.Background(), captchas, cipher, nil, config.ProxyConfig{})
	if err != nil {
		t.Fatalf("RefreshAllBalancesWithProxy: %v", err)
	}
	if len(results) != 1 || results[0].Config == nil || results[0].Config.Type != storage.CaptchaCapMonster || results[0].Error != nil {
		t.Fatalf("scheduled refresh results = %#v", results)
	}
	if atomic.LoadInt32(&balanceCalls) != 2 {
		t.Fatalf("scheduled balance calls = %d, want 2", balanceCalls)
	}

	// 新建渠道可以绑定 CapMonster。
	createBound := fmt.Sprintf(`{"name":"cap-bound-create","type":"newapi","site_url":"https://upstream.invalid","username":"u","password":"fake-pass","captcha_config_id":%d}`, capID)
	rec = doTestJSON(r, http.MethodPost, "/api/channels", createBound)
	if rec.Code != http.StatusOK {
		t.Fatalf("create channel bound to capmonster status = %d body = %s", rec.Code, rec.Body.String())
	}
	var chResp struct {
		Data struct {
			ID              uint  `json:"id"`
			CaptchaConfigID *uint `json:"captcha_config_id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &chResp)
	if chResp.Data.ID == 0 || chResp.Data.CaptchaConfigID == nil || *chResp.Data.CaptchaConfigID != capID {
		t.Fatalf("created channel binding = %#v", chResp.Data)
	}

	// 编辑渠道也可以绑定 CapMonster。
	rec = doTestJSON(r, http.MethodPost, "/api/channels", `{"name":"cap-bound-update","type":"newapi","site_url":"https://upstream.invalid","username":"u","password":"fake-pass"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create plain channel status = %d body = %s", rec.Code, rec.Body.String())
	}
	var plainCh struct {
		Data struct {
			ID uint `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &plainCh)
	rec = doTestJSON(r, http.MethodPut, fmt.Sprintf("/api/channels/%d", plainCh.Data.ID), fmt.Sprintf(`{"captcha_config_id":%d}`, capID))
	if rec.Code != http.StatusOK {
		t.Fatalf("update channel bound to capmonster status = %d body = %s", rec.Code, rec.Body.String())
	}
	stored, err := channels.FindByID(plainCh.Data.ID)
	if err != nil || stored.CaptchaConfigID == nil || *stored.CaptchaConfigID != capID {
		t.Fatalf("updated channel binding = %#v, err = %v", stored, err)
	}

	// 注册后的 provider 真正调用 CapMonster TurnstileTask 并返回 token。
	cfg, _ = captchas.FindByID(capID)
	plainKey, err := cipher.Decrypt(cfg.APIKeyCipher)
	if err != nil {
		t.Fatalf("decrypt api key: %v", err)
	}
	provider, err := captcha.Build(cfg, plainKey)
	if err != nil {
		t.Fatalf("build capmonster provider: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gotToken, err := provider.SolveTurnstile(ctx, siteKey, pageURL)
	if err != nil {
		t.Fatalf("solve turnstile: %v", err)
	}
	if gotToken != token {
		t.Fatalf("token = %q, want %q", gotToken, token)
	}
	if atomic.LoadInt32(&createCalls) != 1 || atomic.LoadInt32(&resultCalls) != 2 {
		t.Fatalf("createTask calls=%d getTaskResult calls=%d", createCalls, resultCalls)
	}
}

func TestCaptchaEnabledDefaultsFalse(t *testing.T) {
	db, closeDB := openCaptchaTestDB(t, filepath.Join(t.TempDir(), "defaults.db"))
	t.Cleanup(closeDB)
	captchas := storage.NewCaptchas(db)

	for _, tc := range []struct {
		name string
		typ  storage.CaptchaProviderType
	}{
		{name: "default-off-capmonster", typ: storage.CaptchaCapMonster},
		{name: "default-off-2captcha", typ: storage.CaptchaTwoCaptcha},
	} {
		cfg := &storage.CaptchaConfig{Name: tc.name, Type: tc.typ, APIKeyCipher: "x"}
		if err := captchas.Create(cfg); err != nil {
			t.Fatalf("create %s: %v", tc.name, err)
		}
		got, err := captchas.FindByID(cfg.ID)
		if err != nil {
			t.Fatalf("reload %s: %v", tc.name, err)
		}
		if got.Enabled {
			t.Fatalf("%s defaulted to enabled", tc.name)
		}
	}
	enabled := &storage.CaptchaConfig{Name: "explicit-enabled", Type: storage.CaptchaCapMonster, APIKeyCipher: "x", Enabled: true}
	if err := captchas.Create(enabled); err != nil {
		t.Fatalf("create explicit-enabled: %v", err)
	}
	gotEnabled, _ := captchas.FindByID(enabled.ID)
	if !gotEnabled.Enabled {
		t.Fatalf("explicit enabled provider did not persist enabled=true")
	}
}
