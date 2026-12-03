#!/bin/bash
set -eu
state=/var/lib/upstream-hub-update
status() {
  printf '%s\n' "$1" > "$state/status.tmp"
  mv -f "$state/status.tmp" "$state/status"
}
IFS= read -r -t 5 -n 32 tag
[[ "$tag" =~ ^v[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$ ]] || exit 1
exec 9>"$state/install.lock"
flock -n 9 || exit 1
printf 1
exec </dev/null >&2
local_tag=upstream-hub-local:astrbot-8947fe3
incoming="ghcr.io/chasecow030-collab/upstream-hub:$tag"
container=upstream-hub-app-1
trap 'status "升级未完成，请在服务器查看 upstream-hub-update 日志"' ERR
status "正在下载 $tag"
files=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$container")
dir=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$container")
project=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$container")
cd "$dir"
export COMPOSE_FILE="${files//,/:}" COMPOSE_PROJECT_NAME="$project"
[[ $(docker inspect -f '{{.Config.Image}}' "$container") == "$local_tag" ]]
old=$(docker inspect -f '{{.Image}}' "$container")
docker pull "$incoming"
backup="upstream-hub-local:before-online-$(date +%Y%m%d%H%M%S)"
docker tag "$old" "$backup"
apply() {
  docker compose up -d --no-deps --pull never --force-recreate --wait --wait-timeout 150 app
}
status "正在安装 $tag"
docker tag "$incoming" "$local_tag"
if apply; then
  status "$tag 已安装，健康检查通过"
else
  docker tag "$old" "$local_tag"
  apply
  status "$tag 健康检查失败，已恢复旧版"
  exit 1
fi
