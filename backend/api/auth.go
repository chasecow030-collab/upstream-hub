package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/bejix/upstream-hub/backend/auth"
	"github.com/gin-gonic/gin"
)

func registerAuth(g *gin.RouterGroup, d *Deps) {
	g.POST("/auth/login", func(c *gin.Context) { login(c, d) })
	g.GET("/auth/me", func(c *gin.Context) { whoami(c, d) })
	two := g.Group("/auth/2fa")
	two.GET("", func(c *gin.Context) { manageFactor(c, d, "status") })
	for _, op := range []string{"setup", "enable", "disable"} {
		two.POST("/"+op, func(c *gin.Context) { manageFactor(c, d, op) })
	}
	g.POST("/auth/logout", func(c *gin.Context) {
		// 无状态 token，客户端丢弃即可；这个接口仅作语义存在。
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
}

type loginInput struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
	Code     string `json:"code"`
}

func login(c *gin.Context, d *Deps) {
	c.Header("Cache-Control", "no-store")
	// 鉴权关闭：任何登录请求都直接成功；前端在 /auth/me 已经知道无需登录。
	authSvc := d.Runtime.CurrentAuth()
	if authSvc == nil {
		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"auth_disabled": true,
				"username":      "anonymous",
			},
		})
		return
	}
	var in loginInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, errors.New("请填写账号和密码"))
		return
	}
	token, exp, err := authSvc.LoginWithCode(in.Username, in.Password, in.Code, c.ClientIP())
	if errors.Is(err, auth.ErrSecondFactor) {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"requires_2fa": true}})
		return
	}
	if err != nil {
		authFailure(c, err, true)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{
			"token":      token,
			"expires_at": exp.Unix(),
			"username":   authSvc.Username(),
		},
	})
}

func authFailure(c *gin.Context, err error, login bool) {
	switch err {
	case auth.ErrCredentials:
		if login {
			fail(c, http.StatusUnauthorized, err)
			return
		}
		fail(c, http.StatusBadRequest, errors.New("管理员密码错误"))
	case auth.ErrThrottled:
		fail(c, http.StatusTooManyRequests, err)
	case auth.ErrInvalidCode, auth.ErrSetupExpired, auth.ErrStateChanged, auth.ErrLoginNotSaved:
		fail(c, http.StatusBadRequest, err)
	default:
		fail(c, http.StatusServiceUnavailable, auth.ErrUnavailable)
	}
}

func manageFactor(c *gin.Context, d *Deps, op string) {
	c.Header("Cache-Control", "no-store")
	svc := d.Runtime.CurrentAuth()
	if svc == nil || c.GetString("authSubject") != svc.Username() {
		fail(c, http.StatusForbidden, errors.New("请先登录 Hub 管理员账号"))
		return
	}
	if op == "status" {
		status, err := svc.SecurityStatus()
		if err != nil {
			authFailure(c, err, false)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": status})
		return
	}
	header := c.GetHeader("Authorization")
	if !strings.HasPrefix(header, "Bearer ") || c.ContentType() != "application/json" {
		fail(c, http.StatusForbidden, errors.New("请使用当前管理员会话"))
		return
	}
	session := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	var in struct {
		Password string `json:"password" binding:"required"`
		Code     string `json:"code"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, errors.New("请填写管理员密码"))
		return
	}
	var result any
	var err error
	if op == "setup" {
		result, err = svc.StartSetup(in.Password, c.ClientIP(), session)
	} else {
		result, err = d.Runtime.ChangeFactor(op == "enable", in.Password, in.Code, c.ClientIP(), session)
	}
	if err != nil {
		authFailure(c, err, false)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// whoami 既是"前端启动探测"接口也是"已登录信息"接口。
//
//   - 鉴权关闭 → 返回 {auth_disabled: true}，前端据此跳过登录页
//   - 鉴权开启但未带 token → 中间件已经在前面 401 拦截，根本走不到这里
//   - 鉴权开启 + 有效 token → 返回 username
func whoami(c *gin.Context, d *Deps) {
	if d.Runtime.CurrentAuth() == nil {
		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"auth_disabled": true,
				"username":      "anonymous",
			},
		})
		return
	}
	sub, _ := c.Get("authSubject")
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"username": sub}})
}
