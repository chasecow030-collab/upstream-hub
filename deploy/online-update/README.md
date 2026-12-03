# 网页升级

首次在运行定制镜像的 Linux 服务器安装 hub-online 安装包。脚本需要 Docker Compose 和 systemd，自动沿用正在运行的 upstream-hub-app-1 的项目、配置文件和数据挂载。脚本为 app 增加一个只读目录，管理员的升级请求由宿主机通过专用 Unix socket 接收。升级服务只接受数字版本号，并只从 ghcr.io/chasecow030-collab/upstream-hub 拉取对应标签。

在服务器文件管理器把压缩包上传到 /root，然后执行以下命令。

~~~sh
cd /root && tar -xzf hub-online-v0.3.2.tar.gz && sh hub-online/update.sh
~~~

登录管理员后台，打开「系统设置 → 检测更新」。有新版时点击「安装」并稍后重新检测。镜像通过健康检查后显示安装结果，失败会尝试恢复之前的镜像。重新创建 app 时请沿用运行中容器记录的 Compose 文件列表，包括 /usr/local/lib/upstream-hub-update/compose.yml。

后续发布时更新 backend/global/version.go 并推送相同版本的 v 标签。仓库的 Actions 需要启用，发布的 GHCR 镜像须允许服务器拉取。工作流在双架构镜像发布成功后创建 GitHub Release。
