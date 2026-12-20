package mainsite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Keep the widget key out of error strings going to anonymous users and Telegram.
type verificationRequired struct{ siteKey string }

func (*verificationRequired) Error() string {
	return "主站需要人机验证，请登录 Hub 后在主站监控中完成验证"
}

var (
	errVerification = errors.New("主站未接受本次人机验证，请重新验证")
	errCredentials  = errors.New("主站未接受普通账号的邮箱或密码")
	errSecondFactor = errors.New("主站账号要求二次验证，当前登录流程暂不支持")
	errRateLimit    = errors.New("主站登录过于频繁，请稍后重试")
)

// LoginErrorCode only exposes known categories, never login responses or tokens.
func LoginErrorCode(err error) string {
	switch {
	case errors.Is(err, errVerification):
		return "verification_failed"
	case errors.Is(err, errCredentials):
		return "invalid_credentials"
	case errors.Is(err, errSecondFactor):
		return "second_factor"
	case errors.Is(err, errRateLimit):
		return "rate_limited"
	default:
		return "login_failed"
	}
}

// VerifyLogin uses the administrator's one-time browser proof. Keep the
// resulting session exclusively in Hub memory.
func VerifyLogin(ctx context.Context, proof string) error {
	base, key, _, err := adminConfig()
	username := strings.TrimSpace(os.Getenv("MAIN_SITE_USERNAME"))
	password := os.Getenv("MAIN_SITE_PASSWORD")
	if err != nil || key == "" || username == "" || password == "" {
		return errors.New("请先配置主站分组和普通账号")
	}
	if strings.TrimSpace(proof) == "" || len(proof) > 2048 {
		return errVerification
	}
	_, err = loginSession(ctx, base, username, password, "", strings.TrimSpace(proof))
	return err
}

type statusError struct{ code int }

func (e *statusError) Error() string {
	return fmt.Sprintf("主站 HTTP %d", e.code)
}

// The browser and Telegram share one in-memory session. Credentials and tokens
// are never returned to callers or written into the source/configuration files.
var userSession struct {
	sync.Mutex
	identity [32]byte
	token    string
	expires  time.Time
}

func turnstileSiteKey(ctx context.Context, base string) (string, error) {
	endpoint := strings.TrimRight(base, "/") + "/api/v1/settings/public"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errors.New("主站公开设置地址无效")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("主站 Turnstile 配置读取失败或超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("主站 Turnstile 配置读取失败（HTTP %d）", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return "", errors.New("主站 Turnstile 配置响应过大或读取失败")
	}
	var payload struct {
		Code int `json:"code"`
		Data struct {
			TurnstileEnabled *bool  `json:"turnstile_enabled"`
			TurnstileSiteKey string `json:"turnstile_site_key"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return "", errors.New("主站 Turnstile 配置响应无效")
	}
	if payload.Code != 0 || payload.Data.TurnstileEnabled == nil {
		return "", errors.New("主站 Turnstile 配置读取失败")
	}
	if !*payload.Data.TurnstileEnabled {
		return "", nil
	}
	siteKey := strings.TrimSpace(payload.Data.TurnstileSiteKey)
	if siteKey == "" {
		return "", errors.New("主站已开启 Turnstile，但公开设置未返回 siteKey")
	}
	return siteKey, nil
}

func sessionToken(ctx context.Context, base, username, password, rejected string) (string, error) {
	return loginSession(ctx, base, username, password, rejected, "")
}

func loginSession(ctx context.Context, base, username, password, rejected, proof string) (string, error) {
	identityJSON, _ := json.Marshal([]string{base, username, password})
	identity := sha256.Sum256(identityJSON)
	userSession.Lock()
	defer userSession.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if userSession.identity == identity && userSession.token != "" &&
		userSession.token != rejected && time.Now().Before(userSession.expires) {
		return userSession.token, nil
	}
	userSession.token = ""
	userSession.identity = identity

	fields := map[string]string{"email": username, "password": password}
	// Check on cache miss only. Polls must not submit a password-only
	// login when an interactive challenge is required.
	siteKey, err := turnstileSiteKey(ctx, base)
	if err != nil {
		return "", err
	}
	if siteKey != "" {
		if proof == "" {
			return "", &verificationRequired{siteKey: siteKey}
		}
		fields["turnstile_token"] = proof
	} else if proof != "" {
		return "", errors.New("主站验证方式已变化，请刷新分组")
	}
	body, _ := json.Marshal(fields)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/auth/login", bytes.NewReader(body))
	if err != nil {
		return "", errors.New("主站登录地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("主站账号登录请求失败或超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Do not echo login responses: an upstream can include submitted secrets.
		switch resp.StatusCode {
		case http.StatusBadRequest:
			var failure struct {
				Reason string `json:"reason"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&failure) == nil && failure.Reason == "TURNSTILE_VERIFICATION_FAILED" {
				return "", errVerification
			}
		case http.StatusUnauthorized:
			return "", errCredentials
		case http.StatusTooManyRequests:
			return "", errRateLimit
		}
		return "", fmt.Errorf("主站账号登录失败（HTTP %d），请检查账号密码及登录验证要求", resp.StatusCode)
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return "", errors.New("主站登录响应过大或读取失败")
	}
	var payload struct {
		Code int `json:"code"`
		Data struct {
			Requires2FA bool   `json:"requires_2fa"`
			AccessToken string `json:"access_token"`
			ExpiresIn   int64  `json:"expires_in"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &payload) != nil || payload.Code != 0 {
		return "", errors.New("主站登录响应无效，请检查账号密码及登录验证要求")
	}
	if payload.Data.Requires2FA {
		return "", errSecondFactor
	}
	token := strings.TrimSpace(payload.Data.AccessToken)
	if token == "" {
		return "", errors.New("主站登录未返回有效会话，请检查账号的登录验证要求")
	}
	seconds := payload.Data.ExpiresIn
	if seconds <= 0 || seconds > 86400 {
		seconds = 3600 // Bound missing/invalid expiry and periodically reauthenticate.
	}
	ttl := time.Duration(seconds) * time.Second
	// Refresh shortly before expiry, including short-lived sessions.
	margin := ttl / 10
	if margin > 30*time.Second {
		margin = 30 * time.Second
	}
	userSession.token = token
	userSession.expires = time.Now().Add(ttl - margin)
	return token, nil
}

func readUserMatrix(ctx context.Context, base, username, password, window string) ([]object, error) {
	token, err := sessionToken(ctx, base, username, password, "")
	if err != nil {
		return nil, err
	}
	endpoint := base + "/api/v1/channel-monitor-v2/matrix?group_by=platform_group&range=" + window
	rows, err := read(ctx, endpoint, "", token, "items", "result", "matrix")
	var upstreamError *statusError
	if errors.As(err, &upstreamError) && upstreamError.code == http.StatusUnauthorized {
		// Retry exactly once. Concurrent failures reuse the already replaced token.
		token, err = sessionToken(ctx, base, username, password, token)
		if err != nil {
			return nil, err
		}
		rows, err = read(ctx, endpoint, "", token, "items", "result", "matrix")
	}
	if err != nil {
		message := err.Error()
		for _, secret := range []string{password, token} {
			if secret != "" {
				message = strings.ReplaceAll(message, secret, "[已隐藏]")
			}
		}
		return nil, errors.New(message)
	}
	return rows, nil
}
