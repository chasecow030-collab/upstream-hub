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
	"strings"
	"sync"
	"time"
)

type statusError struct {
	code   int
	detail string
}

func (e *statusError) Error() string {
	if e.detail != "" {
		return fmt.Sprintf("主站 HTTP %d（%s）", e.code, e.detail)
	}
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

func sessionToken(ctx context.Context, base, username, password, rejected string) (string, error) {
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

	body, _ := json.Marshal(map[string]string{"email": username, "password": password})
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
		return "", errors.New("主站账号要求二次验证，当前自动登录不支持此登录流程")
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
