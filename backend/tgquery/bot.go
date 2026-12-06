// Package tgquery handles read-only main-site queries from an explicitly configured Telegram chat.
package tgquery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bejix/upstream-hub/backend/mainsite"
)

type bot struct {
	endpoint, username string
	chat               int64
	client             *http.Client
	load               func(context.Context, string) (mainsite.Report, error)
}
type message struct {
	Chat struct {
		ID int64 `json:"id"`
	} `json:"chat"`
	Text string `json:"text"`
}
type update struct {
	ID      int64    `json:"update_id"`
	Message *message `json:"message"`
}
type apiFailure struct{ status, retry int }

func (e apiFailure) Error() string { return fmt.Sprintf("Telegram HTTP/API %d", e.status) }

func Run(ctx context.Context, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	token := strings.TrimSpace(os.Getenv("TG_QUERY_TOKEN"))
	chat := strings.TrimSpace(os.Getenv("TG_QUERY_CHAT_ID"))
	if token == "" && chat == "" {
		return
	}
	id, err := strconv.ParseInt(chat, 10, 64)
	if err != nil || id == 0 || token == "" || strings.ContainsAny(token, "/?# \t\r\n") {
		log.Warn("Telegram query disabled: check TG_QUERY_TOKEN and numeric TG_QUERY_CHAT_ID")
		return
	}
	b := bot{endpoint: "https://api.telegram.org/bot" + token + "/", chat: id, load: mainsite.Load,
		client: &http.Client{Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	var offset int64
	for ctx.Err() == nil {
		var err error
		if b.username == "" {
			var me struct{ Username string }
			err = b.form(ctx, "getMe", nil, &me)
			if err == nil && me.Username == "" {
				err = errors.New("missing bot identity")
			}
			if err == nil {
				b.username = me.Username
				log.Info("Telegram query connected", "bot", me.Username)
			}
		}
		if err == nil {
			err = b.poll(ctx, &offset, log)
		}
		if err != nil && ctx.Err() == nil {
			var fail apiFailure
			delay := 5
			if errors.As(err, &fail) {
				log.Warn("Telegram query connection failed", "status", fail.status)
				if fail.status == 409 || fail.status == 401 {
					delay = 60
				}
				if fail.retry > delay {
					delay = fail.retry
				}
			} else {
				log.Warn("Telegram query connection failed; check server network")
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(delay) * time.Second):
			}
		}
	}
}

func (b *bot) call(ctx context.Context, method, contentType string, body io.Reader, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint+method, body)
	if err != nil {
		return errors.New("invalid Telegram request")
	}
	req.Header.Set("Content-Type", contentType)
	res, err := b.client.Do(req)
	if err != nil {
		return errors.New("Telegram network error")
	}
	defer res.Body.Close()
	var envelope struct {
		OK         bool            `json:"ok"`
		Result     json.RawMessage `json:"result"`
		Code       int             `json:"error_code"`
		Parameters struct {
			Retry int `json:"retry_after"`
		} `json:"parameters"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&envelope)
	if res.StatusCode != 200 || !envelope.OK || err != nil {
		code := envelope.Code
		if code == 0 {
			code = res.StatusCode
		}
		return apiFailure{code, envelope.Parameters.Retry}
	}
	if result != nil {
		return json.Unmarshal(envelope.Result, result)
	}
	return nil
}
func (b *bot) form(ctx context.Context, method string, values url.Values, result any) error {
	return b.call(ctx, method, "application/x-www-form-urlencoded", strings.NewReader(values.Encode()), result)
}
func (b *bot) poll(ctx context.Context, offset *int64, log *slog.Logger) error {
	var updates []update
	args := url.Values{"timeout": {"25"}, "limit": {"20"}, "allowed_updates": {`["message"]`}, "offset": {strconv.FormatInt(*offset, 10)}}
	if err := b.form(ctx, "getUpdates", args, &updates); err != nil {
		return err
	}
	for _, u := range updates {
		if u.ID < *offset {
			continue
		}
		if u.Message != nil && u.Message.Chat.ID == b.chat {
			if err := b.reply(ctx, u.Message.Text); err != nil && ctx.Err() == nil {
				log.Warn("Telegram query reply failed", "reason", err.Error())
			}
		}
		*offset = u.ID + 1
	}
	return nil
}

const help = "📊 主站查询\n━━━━━━━━━━━━\n\n💰 /流水 或 /flow\n查询今日 API 消费与余额充值收款\n\n📈 /rate 或 /倍率\n查询分组倍率\n\n🩺 /status\n查询健康状态与原因\n\n🖼️ /channelimage 或 /渠道图\n查询最近 30 个时段的状态图\n\n⏱️ 可追加 90m、24h、7d、30d，例如 /status 7d。默认 24h。"

func (b *bot) reply(ctx context.Context, text string) error {
	parts := strings.Fields(text)
	if len(parts) == 0 || !strings.HasPrefix(parts[0], "/") {
		return nil
	}
	command, to, targeted := strings.Cut(strings.ToLower(parts[0]), "@")
	if targeted && !strings.EqualFold(to, b.username) {
		return nil
	}
	switch command {
	case "/flow", "/流水":
		if len(parts) != 1 {
			return b.send(ctx, "请发送 /流水 查询今天。")
		}
		return b.send(ctx, dailyFlow(ctx, time.Now()))
	case "/start", "/help":
		return b.send(ctx, help)
	case "/rate", "/multiplier", "/倍率", "/status", "/channelimage", "/渠道图":
	default:
		return nil
	}
	window := "24h"
	if len(parts) > 1 {
		window = strings.ToLower(parts[1])
	}
	if len(parts) > 2 || !(window == "90m" || window == "24h" || window == "7d" || window == "30d") {
		return b.send(ctx, "⚠️ 统计窗口无效\n━━━━━━━━━━━━\n可用窗口：90m、24h、7d、30d\n例如：/status 7d")
	}
	report, err := b.load(ctx, window)
	if err != nil {
		return b.send(ctx, "⚠️ 主站查询失败\n━━━━━━━━━━━━\n" + err.Error())
	}
	if len(report.Groups) == 0 {
		return b.send(ctx, "ℹ️ 当前没有启用的倍率分组。")
	}
	switch command {
	case "/channelimage", "/渠道图":
		if report.Warning != "" {
			return b.send(ctx, report.Warning)
		}
		return b.images(ctx, report.Groups, window)
	}
	var blocks []string
	if report.Warning != "" {
		blocks = append(blocks, "⚠️ "+report.Warning)
	}
	for _, g := range report.Groups {
		if command == "/status" {
			line := fmt.Sprintf("%s %s\n状态：%s", healthEmoji(g.Health), g.Name, g.Health)
			if len(g.Reasons) > 0 {
				line += "\n原因：" + strings.Join(g.Reasons, "；")
			}
			if g.Cache != nil {
				line += fmt.Sprintf("\n缓存命中率：%.1f%%", 100**g.Cache)
			}
			blocks = append(blocks, line)
		} else {
			line := fmt.Sprintf("📈 %s\n平台：%s\n倍率：%g×", g.Name, g.Platform, g.Rate)
			if g.Peak != nil {
				line += fmt.Sprintf("\n高峰倍率：%g×", *g.Peak)
			}
			if g.Markup != nil {
				line += fmt.Sprintf("\n动态加成：+%g×", *g.Markup)
			}
			blocks = append(blocks, line)
		}
	}
	return b.send(ctx, "📊 主站监控 · "+window+"\n━━━━━━━━━━━━\n\n"+strings.Join(blocks, "\n\n━━━━━━━━━━━━\n\n"))
}

func healthEmoji(health string) string {
	switch health {
	case "健康":
		return "🟢"
	case "警告":
		return "🟡"
	case "异常":
		return "🔴"
	default:
		return "⚪"
	}
}
func (b *bot) send(ctx context.Context, text string) error {
	// Telegram limits text length. This also leaves room for surrogate pairs.
	for r := []rune(text); len(r) > 0; {
		n := min(len(r), 2000)
		if n < len(r) {
			if end := strings.LastIndex(string(r[:n]), "\n"); end > 0 {
				n = len([]rune(string(r[:n])[:end])) + 1
			}
		}
		values := url.Values{"chat_id": {strconv.FormatInt(b.chat, 10)}, "text": {string(r[:n])}}
		if err := b.form(ctx, "sendMessage", values, nil); err != nil {
			return err
		}
		r = r[n:]
	}
	return nil
}
func (b *bot) images(ctx context.Context, groups []mainsite.Group, window string) error {
	for start := 0; start < len(groups); start += 8 {
		page := groups[start:min(start+8, len(groups))]
		caption := fmt.Sprintf("🖼️ 主站监控 · %s · 第 %d/%d 页\n━━━━━━━━━━━━\n近 30 个时段，从左到右。\n🟢 健康 · 🟡 警告 · 🔴 异常 · ⚪ 无数据。", window, start/8+1, (len(groups)+7)/8)
		for i, g := range page {
			name := []rune(g.Name)
			if len(name) > 32 {
				name = append(name[:31], '…')
			}
			caption += fmt.Sprintf("\n\n%d. %s %s\n状态：%s", i+1, healthEmoji(g.Health), string(name), g.Health)
		}
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("chat_id", strconv.FormatInt(b.chat, 10))
		_ = w.WriteField("caption", caption)
		photo, err := w.CreateFormFile("photo", "main-site.png")
		if err != nil {
			return err
		}
		if err = drawChart(photo, page); err != nil {
			return err
		}
		if err = w.Close(); err != nil {
			return err
		}
		if err = b.call(ctx, "sendPhoto", w.FormDataContentType(), &buf, nil); err != nil {
			return err
		}
	}
	return nil
}
