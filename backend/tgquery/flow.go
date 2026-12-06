package tgquery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

type flowSource struct{ base, key string }

var flowClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var invalidReport = errors.New("主站报表字段缺失或格式不兼容")

func dailyFlow(ctx context.Context, now time.Time) string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("MAIN_SITE_URL")), "/")
	uri, err := url.Parse(base)
	key := strings.TrimSpace(os.Getenv("MAIN_SITE_ADMIN_KEY"))
	if err != nil || uri.Hostname() == "" || uri.Scheme != "https" || uri.User != nil || uri.RawQuery != "" || uri.Fragment != "" || key == "" {
		return "请配置 HTTPS 主站地址和只读管理员 Key"
	}
	source := flowSource{base, key}
	day := now.In(time.FixedZone("UTC+8", 8*3600))
	date := day.Format(time.DateOnly)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var usage struct {
		Cost *json.Number `json:"total_actual_cost"`
	}
	usageText := ""
	err = source.read(ctx, "/usage/stats?timezone=Asia%2FShanghai&start_date="+date+"&end_date="+date, "usage.read", &usage)
	if err == nil && usage.Cost == nil {
		err = invalidReport
	}
	if err != nil {
		usageText = "暂不可用（" + err.Error() + "）"
	} else {
		usageText = usage.Cost.String() + " USD"
	}
	receipts, err := source.receipts(ctx, day)
	if err != nil {
		receipts = "暂不可用（" + err.Error() + "）"
	}
	return fmt.Sprintf("💰 主站流水 · %s（北京时间）\n━━━━━━━━━━━━\n\n💸 API 实际扣费：%s\n\n💳 余额充值收款（退款前）：%s", date, usageText, receipts)
}

func (s flowSource) read(ctx context.Context, path, scope string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/api/v1/admin"+path, nil)
	if err != nil {
		return errors.New("主站地址无效")
	}
	req.Header.Set("x-api-key", s.key)
	req.Header.Set("Accept", "application/json")
	res, err := flowClient.Do(req)
	if err != nil {
		return errors.New("请求超时或主站不可达")
	}
	defer res.Body.Close()
	if res.StatusCode == 403 {
		return fmt.Errorf("403，请核对 %s 权限", scope)
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("主站 HTTP %d", res.StatusCode)
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("主站响应读取失败")
	}
	var envelope struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &envelope) != nil || envelope.Code == nil || *envelope.Code != 0 || string(envelope.Data) == "null" || json.Unmarshal(envelope.Data, dst) != nil {
		return invalidReport
	}
	return nil
}

type flowOrder struct {
	ID       int64        `json:"id"`
	Type     string       `json:"order_type"`
	Paid     *time.Time   `json:"paid_at"`
	Amount   *json.Number `json:"pay_amount"`
	Currency string       `json:"currency"`
	Status   string       `json:"status"`
}

func (s flowSource) receipts(ctx context.Context, day time.Time) (string, error) {
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
	end := start.AddDate(0, 0, 1)
	amounts := map[string]*big.Rat{}
	seen := map[int64]bool{}
	initialTotal := -1
	for page := 1; ; page++ {
		var batch struct {
			Items []flowOrder `json:"items"`
			Total *int        `json:"total"`
			Page  int         `json:"page"`
			Size  int         `json:"page_size"`
		}
		path := fmt.Sprintf("/payment/orders?order_type=balance&page_size=100&page=%d", page)
		if err := s.read(ctx, path, "payment.read", &batch); err != nil {
			return "", err
		}
		if batch.Total == nil || *batch.Total < 0 || batch.Items == nil || batch.Page != page || batch.Size <= 0 || len(batch.Items) > batch.Size {
			return "", invalidReport
		}
		if page == 1 {
			initialTotal = *batch.Total
		}
		if *batch.Total != initialTotal {
			return "", errors.New("查询期间订单有变动，请重试")
		}
		for _, o := range batch.Items {
			if o.ID <= 0 || o.Type != "balance" {
				return "", invalidReport
			}
			if seen[o.ID] {
				return "", errors.New("订单分页有变动，请重试")
			}
			seen[o.ID] = true
			if o.Paid == nil {
				switch strings.ToUpper(o.Status) {
				case "PENDING", "CANCELLED", "CANCELED", "EXPIRED", "FAILED":
					continue
				}
				return "", invalidReport
			}
			if o.Paid.Before(start) || !o.Paid.Before(end) {
				continue
			}
			if o.Currency == "" || len(o.Currency) > 12 || strings.Trim(o.Currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" || o.Amount == nil {
				return "", invalidReport
			}
			amount, ok := new(big.Rat).SetString(o.Amount.String())
			if !ok || amount.Sign() < 0 {
				return "", invalidReport
			}
			if amounts[o.Currency] == nil {
				amounts[o.Currency] = new(big.Rat)
			}
			amounts[o.Currency].Add(amounts[o.Currency], amount)
		}
		if len(seen) == initialTotal {
			break
		}
		if len(seen) > initialTotal || len(batch.Items) < batch.Size {
			return "", invalidReport
		}
	}
	if len(amounts) == 0 {
		return "0（今日无已付款充值）", nil
	}
	var lines []string
	for currency, total := range amounts {
		lines = append(lines, currency+" "+total.FloatString(2))
	}
	sort.Strings(lines)
	return strings.Join(lines, "，"), nil
}
