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

## 分组状态条

监控顶部显示分组整体状态和上次读取时间。每个分组显示所选窗口最近的 30 个时段。
绿色表示健康，橙色表示警告，红色表示异常，灰色表示缺少健康判定。
悬停或轻点状态条可查看时段详情。键盘聚焦状态条后用方向键切换，Home 和 End
跳到两端，Esc 关闭提示。点击分组名可展开该分组的历史警告和异常。

分组和时段数据来自原有矩阵请求。时段可用率由有效错误率换算。主站未返回时间时，
使用相对位置标识时段。若记录不满 30 个时段，左侧以灰色补齐。
历史记录展示主站对时段的判定，无法推断故障的实际持续时间或是否已解决。

## 主站可用账号与列表

首页顶部第一项「可用账号」显示可用数与总数。点击可跳转至「AstrBot · 主站监控」。
账号列表固定展示，收起主站分组不影响列表。数量和列表来自同一次
主站快照，按唯一账号 ID 计数并排序。统计范围为当前管理凭据可见的账号，与普通账号的分组
可见范围及历史统计窗口相互独立。同一账号加入多个分组时只计一次。列表显示首个分组，
若精简列表仅提供分组 ID，优先用分组监控中可见的名称，未匹配时显示编号。

已登录 Hub 的用户可按名称、ID、分组或平台搜索，按平台和状态筛选，每页 8 个账号。
“全部不可用”包含限流、过载、临时停调、已暂停、异常及其他不可用状态。
限制到期时间以浏览器本地时区显示，仅对应当前展示的限制，实际可用性以下次快照为准。
搜索、筛选和翻页只在浏览器中进行。匿名访问只返回数量，明细为 `null`。

Hub 使用原有管理凭据只读查询。受限管理 Key 优先使用 `GET /api/v1/admin/accounts?lite=1`，
不要求 Ops 访问权限。账号须处于 active 状态、允许调度，且没有尚未到期的限流、过载或临时停调，
才计入可用数。缺少状态或调度字段、分页异常时，Hub 不展示不完整的统计。

其他管理凭据优先使用 `GET /api/v1/admin/ops/account-availability` 的 `is_available`。
当首选接口返回 403、404，或 Ops 提示实时监控已关闭时，Hub 用相同凭据尝试另一接口。
认证失败（401）时直接提示核对 Hub 凭据。仅有分组读取权限无法获取账号列表。

`GET /api/main-site/accounts` 对已登录用户返回数量、展示用的 ID、名称、平台、分组、状态及限制到期时间。
精简列表模式同时返回额度，匿名访问只返回数量和空的明细标记。
Hub 不保存账号明细，不转发凭据或原始错误，不提供账号操作，也不会自动修改主站设置。
页面在前台时每 30 秒刷新，也可以通过顶栏刷新。账号读取失败时，账号栏显示“—”并单独提示重试，
原有分组监控不受影响。

## 账号的 5 小时与 7 天额度

精简列表模式直接复用同一次分页查询的额度，不发起第二次查询。Ops 模式下，已登录用户进入首页且
列表中有账号时，Hub 单独请求 `GET /api/main-site/account-quotas`，额度读取失败时保留 Ops 账号列表。
后端只读分页获取 `GET /api/v1/admin/accounts?lite=1`，每页 100 条，上限 100 页，整体超时 15 秒。
按账号 ID 关联用量，随首页前台刷新，离开首页后停止额度轮询。
Hub 不调用主动用量查询、刷新令牌、重置额度或写入接口，不把账号原始数据转发给浏览器。

优先显示主站已存的 Codex 百分比或 Anthropic 被动采样比例。缺少比例时，若对应窗口
同时提供美元费用与上限，显示费用占比。周额度指主站的 7 天窗口。重置时间采用浏览器本地时区。
无采样显示“暂无数据”，窗口已过期显示“待更新”。悬停、聚焦或轻点用量条可查看余量和已知的采样时间。

已用达到 80% 时显示橙色预警，达到 100% 时显示红色。预警统计当前筛选结果中的账号数。
打开“查看预测”后，根据重置时间回推窗口起点，按起点至采样时刻的平均用量线性估算，
用虚线表示预计新增用量。缺少采样时间、重置时间或窗口已采样不足 5 分钟时不推算。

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
