package captcha

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bejix/upstream-hub/backend/storage"
	"github.com/go-resty/resty/v2"
)

func init() {
	Register(storage.CaptchaCapMonster, func(c Config) Provider { return newCapMonster(c) })
}

// capMonster 对接 https://capmonster.cloud 的 TurnstileTask（支持 Cloudflare Turnstile）。
//
// 协议与 2Captcha / AntiCaptcha / YesCaptcha 同源：
//
//	POST /createTask     -> { errorId, taskId }
//	POST /getTaskResult  -> { status: "ready", solution: { token } } 或 status: "processing"
//	POST /getBalance     -> { errorId, balance }
//
// TurnstileTask 省略代理字段时由 CapMonster 内置代理求解；Hub 的代理开关仅控制
// 访问 CapMonster API 本身是否走系统全局代理，与其他打码 provider 行为一致。
// 在拿到 ready 之前每 2 秒轮询一次，最多约 120 秒。
type capMonster struct {
	cfg    Config
	http   *resty.Client
	base   string
	taskID json.RawMessage
}

func newCapMonster(c Config) *capMonster {
	base := strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
	if base == "" {
		base = "https://api.capmonster.cloud"
	}
	return &capMonster{
		cfg:  c,
		http: resty.New().SetTimeout(30 * time.Second),
		base: base,
	}
}

func (p *capMonster) SetProxy(proxyURL string) {
	if proxyURL != "" {
		p.http.SetProxy(proxyURL)
	}
}

type capMonsterCreateResp struct {
	ErrorID          int             `json:"errorId"`
	ErrorCode        string          `json:"errorCode"`
	ErrorDescription string          `json:"errorDescription"`
	TaskID           json.RawMessage `json:"taskId"`
}

type capMonsterResultResp struct {
	ErrorID          int    `json:"errorId"`
	ErrorCode        string `json:"errorCode"`
	ErrorDescription string `json:"errorDescription"`
	Status           string `json:"status"` // "ready" | "processing"
	Solution         struct {
		Token string `json:"token"`
	} `json:"solution"`
}

func normalizeCapMonsterTaskID(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("capmonster: missing taskId")
	}
	var id int64
	if err := json.Unmarshal(trimmed, &id); err == nil {
		if id <= 0 {
			return nil, fmt.Errorf("capmonster: invalid taskId %d", id)
		}
		return trimmed, nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		text = strings.TrimSpace(text)
		if text == "" || text == "0" {
			return nil, errors.New("capmonster: empty taskId")
		}
		if n, err := strconv.ParseInt(text, 10, 64); err == nil && n > 0 {
			return json.RawMessage(strconv.FormatInt(n, 10)), nil
		}
		return json.Marshal(text)
	}
	return nil, fmt.Errorf("capmonster: invalid taskId %s", string(trimmed))
}

func (p *capMonster) SolveTurnstile(ctx context.Context, siteKey, pageURL string) (string, error) {
	if p.cfg.APIKey == "" {
		return "", errors.New("capmonster: api key is empty")
	}
	if siteKey == "" {
		return "", errors.New("capmonster: siteKey is empty")
	}

	taskID, err := p.createTask(ctx, siteKey, pageURL)
	if err != nil {
		return "", err
	}

	deadline := time.Now().Add(120 * time.Second)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
			if time.Now().After(deadline) {
				return "", errors.New("capmonster: timed out waiting for solution")
			}
			token, ready, err := p.fetchResult(ctx, taskID)
			if err != nil {
				return "", err
			}
			if ready {
				return token, nil
			}
		}
	}
}

func (p *capMonster) createTask(ctx context.Context, siteKey, pageURL string) (json.RawMessage, error) {
	body := map[string]any{
		"clientKey": p.cfg.APIKey,
		"task": map[string]any{
			"type":       "TurnstileTask",
			"websiteURL": pageURL,
			"websiteKey": siteKey,
		},
	}
	resp, err := p.http.R().
		SetContext(ctx).
		SetHeader("Content-Type", "application/json").
		SetBody(body).
		Post(p.base + "/createTask")
	if err != nil {
		return nil, fmt.Errorf("capmonster createTask http: %w", err)
	}
	var r capMonsterCreateResp
	if err := json.Unmarshal(resp.Body(), &r); err != nil {
		return nil, fmt.Errorf("capmonster createTask decode (http %d): %w", resp.StatusCode(), err)
	}
	if r.ErrorID != 0 {
		return nil, fmt.Errorf("capmonster createTask: %s %s", r.ErrorCode, r.ErrorDescription)
	}
	taskID, err := normalizeCapMonsterTaskID(r.TaskID)
	if err != nil {
		return nil, err
	}
	p.taskID = taskID
	return taskID, nil
}

func (p *capMonster) fetchResult(ctx context.Context, taskID json.RawMessage) (string, bool, error) {
	resp, err := p.http.R().
		SetContext(ctx).
		SetHeader("Content-Type", "application/json").
		SetBody(map[string]any{
			"clientKey": p.cfg.APIKey,
			"taskId":    taskID,
		}).
		Post(p.base + "/getTaskResult")
	if err != nil {
		return "", false, fmt.Errorf("capmonster getTaskResult http: %w", err)
	}
	var r capMonsterResultResp
	if err := json.Unmarshal(resp.Body(), &r); err != nil {
		return "", false, fmt.Errorf("capmonster getTaskResult decode (http %d): %w", resp.StatusCode(), err)
	}
	if r.ErrorID != 0 {
		return "", false, fmt.Errorf("capmonster getTaskResult: %s %s", r.ErrorCode, r.ErrorDescription)
	}
	switch r.Status {
	case "ready":
		if r.Solution.Token == "" {
			return "", false, errors.New("capmonster: ready but empty token")
		}
		return r.Solution.Token, true, nil
	case "processing", "":
		return "", false, nil
	default:
		return "", false, fmt.Errorf("capmonster getTaskResult: unexpected status %q", r.Status)
	}
}
