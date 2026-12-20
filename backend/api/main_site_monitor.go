package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/bejix/upstream-hub/backend/mainsite"
	"github.com/gin-gonic/gin"
)

func registerMainSiteMonitor(api *gin.RouterGroup) {
	// No cookie or URL-only authentication for the interactive login flow.
	owner := func(c *gin.Context) bool {
		token, hasBearer := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		return c.GetString("authSubject") != "" && hasBearer && strings.TrimSpace(token) != ""
	}
	api.GET("/main-site/monitor", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		load := mainsite.Load
		if owner(c) {
			load = mainsite.LoadDashboard
		}
		report, err := load(c.Request.Context(), c.DefaultQuery("range", "24h"))
		if err != nil {
			fail(c, http.StatusBadGateway, err)
			return
		}
		c.JSON(http.StatusOK, report)
	})

	api.POST("/main-site/verify", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !owner(c) {
			c.JSON(http.StatusForbidden, gin.H{"error": "请先登录 Hub 管理员账号"})
			return
		}
		var input struct {
			Proof string `json:"turnstile_token"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
		decoder.DisallowUnknownFields()
		if c.ContentType() != "application/json" || decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF ||
			strings.TrimSpace(input.Proof) == "" || len(input.Proof) > 2048 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "验证结果无效，请重新验证"})
			return
		}
		if err := mainsite.VerifyLogin(c.Request.Context(), input.Proof); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": mainsite.LoginErrorCode(err), "error": "未能完成主站登录"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
}
