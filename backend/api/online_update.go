package api

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const updateDirectory = "/run/upstream-hub-update"

var stableTag = regexp.MustCompile(`^v[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)

func registerOnlineUpdate(api *gin.RouterGroup, d *Deps) {
	api.POST("/settings/update", func(c *gin.Context) {
		if c.GetString("authSubject") == "" || !strings.HasPrefix(c.GetHeader("Authorization"), "Bearer ") {
			c.JSON(http.StatusForbidden, gin.H{"error": "请启用后台登录，并使用管理员账号登录后升级"})
			return
		}
		var request struct {
			Version string `json:"version"`
		}
		if c.ShouldBindJSON(&request) != nil || !stableTag.MatchString(request.Version) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请选择正式发布版本"})
			return
		}
		v := buildVersionResponse(c.Request.Context(), d, true)
		if !v.UpdateAvailable || v.LatestVersion != request.Version {
			c.JSON(http.StatusConflict, gin.H{"error": "版本信息已变化或暂时不可用，请重新检测"})
			return
		}
		conn, err := net.DialTimeout("unix", filepath.Join(updateDirectory, "install.sock"), 3*time.Second)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "请先在服务器安装网页升级服务"})
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(4 * time.Second))
		if _, err := conn.Write([]byte(request.Version + "\n")); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "提交升级请求失败"})
			return
		}
		var ack [1]byte
		if _, err := conn.Read(ack[:]); err != nil || ack[0] != '1' {
			c.JSON(http.StatusConflict, gin.H{"error": "升级服务忙，请稍后重新检测"})
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"version": request.Version})
	})
}

func onlineUpdateStatus() string {
	b, err := os.ReadFile(filepath.Join(updateDirectory, "status"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
