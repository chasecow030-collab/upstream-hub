package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-hub/backend/mainsite"
	"github.com/gin-gonic/gin"
)

// Keep only the eligible IDs from the latest authenticated list. No account
// details, keys or usage responses are stored here.
type fiveHourQueries struct {
	mu       sync.Mutex
	eligible map[int64]time.Time
	expires  time.Time
}

func (q *fiveHourQueries) update(items []mainsite.AccountItem) {
	q.mu.Lock()
	defer q.mu.Unlock()
	next := make(map[int64]time.Time)
	for _, item := range items {
		if item.CanQueryFiveHour {
			next[item.ID] = q.eligible[item.ID]
		}
	}
	q.eligible = next
	q.expires = time.Now().Add(5 * time.Minute)
}

func (q *fiveHourQueries) reserve(id int64) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	last, ok := q.eligible[id]
	if !ok || !now.Before(q.expires) {
		return http.StatusForbidden
	}
	if now.Sub(last) < 15*time.Second {
		return http.StatusTooManyRequests
	}
	q.eligible[id] = now
	return http.StatusOK
}

func (q *fiveHourQueries) query(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.GetString("authSubject") == "" || !strings.HasPrefix(c.GetHeader("Authorization"), "Bearer ") {
		fail(c, http.StatusForbidden, errors.New("请先登录 Hub 查询账号额度"))
		return
	}
	var input struct {
		Confirm bool `json:"confirm"`
	}
	raw := c.Param("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	body, readErr := io.ReadAll(c.Request.Body)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw || c.ContentType() != "application/json" || readErr != nil || json.Unmarshal(body, &input) != nil || !input.Confirm {
		fail(c, http.StatusBadRequest, errors.New("请确认本次单账号查询"))
		return
	}
	switch q.reserve(id) {
	case http.StatusForbidden:
		fail(c, http.StatusForbidden, errors.New("当前列表未授权查询该账号，请刷新账号列表"))
		return
	case http.StatusTooManyRequests:
		fail(c, http.StatusTooManyRequests, errors.New("该账号刚查询过，请等待 15 秒再试"))
		return
	}
	usage, err := mainsite.QueryFiveHour(c.Request.Context(), id)
	if err != nil {
		fail(c, http.StatusBadGateway, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": usage})
}
