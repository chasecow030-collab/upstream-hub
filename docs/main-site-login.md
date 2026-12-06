# 主站监控账号密码登录

“AstrBot · 主站监控”的普通账号登录不再读取手动配置的 `MAIN_SITE_USER_JWT`。
在 Hub 服务器配置以下变量，账号应使用主站普通用户的登录邮箱：

```dotenv
MAIN_SITE_URL=https://你的主站域名
MAIN_SITE_ADMIN_KEY=已有的受限分组读取Key
MAIN_SITE_USERNAME=主站普通账号邮箱
MAIN_SITE_PASSWORD='主站普通账号密码'
```

这里的账号密码属于 Sub2API 主站，不是 Hub 后台的 `ADMIN_USERNAME` / `ADMIN_PASSWORD`。
密码只在服务器 `.env` 中填写，不要提交到 GitHub；保持 `APP_SECRET` 原值。
若密码包含单引号，按 Docker Compose 的 `.env` 规则转义为 `\'`。

后端向配置的主站 `/api/v1/auth/login` 提交邮箱和密码，自动获取短期会话。
会话只保存在后端内存，到期前重新登录。监控遇到 HTTP 401 时自动重登并重试一次，
HTTP 403、限流和服务端故障不会触发反复登录，也不会回退为管理员监控。
主站要求二次验证或验证码时，当前自动登录会报错，需要使用主站支持的自动化登录方式。

## 使用仓库默认 Compose

更新程序和 `docker-compose.yml`，在 `.env` 填写上面四项，然后运行：

```sh
docker compose up -d --no-deps --force-recreate app
```

仅 `docker restart` 不会读取新的环境变量。更新后在首页点击主站监控的“重试”。

## 已使用定制 Compose / 网页升级的旧部署

网页升级会保留原来的 Compose 配置，仅升级镜像不会自动补齐新环境变量。
在现有项目目录的 `.env` 中填写账号密码，并在原来传递 `MAIN_SITE_USER_JWT`
的 Compose 文件中增加：

```yaml
services:
  app:
    environment:
      MAIN_SITE_USERNAME: ${MAIN_SITE_USERNAME:?请在.env填写主站普通账号邮箱}
      MAIN_SITE_PASSWORD: ${MAIN_SITE_PASSWORD:?请在.env填写主站普通账号密码}
```

保留原有 `MAIN_SITE_URL`、`MAIN_SITE_ADMIN_KEY` 以及其他部署配置。旧 JWT 项可移除；
即使保留，新程序也不会用它登录。在容器仍运行时执行下列 Bash 命令，沿用其项目名、
工作目录和完整 Compose 文件列表，只重新创建 app：

```bash
(
  set -eu
  container=upstream-hub-app-1
  project=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$container")
  directory=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$container")
  files=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$container")
  test -n "$project" && test -d "$directory" && test -n "$files"
  export COMPOSE_PROJECT_NAME="$project"
  export COMPOSE_FILE="$(printf '%s' "$files" | tr ',' ':')"
  cd "$directory"
  docker compose config --quiet
  docker compose up -d --no-deps --no-build --pull never --force-recreate --wait app
)
```

以上命令使用本机已有镜像，需要先安装包含账号密码登录功能的程序版本。
如果出现“请配置 MAIN_SITE_USERNAME、MAIN_SITE_PASSWORD”，说明新变量未传入容器。
如果提示登录失败，请核对普通账号邮箱、密码以及主站的登录验证要求。
