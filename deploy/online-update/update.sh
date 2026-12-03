#!/bin/sh
set -eu
cd "$(dirname "$0")"
kit=$(pwd)
container=upstream-hub-app-1
tag=upstream-hub-local:astrbot-8947fe3
base=$(docker inspect -f '{{.Image}}' "$container")
current=$(docker inspect -f '{{.Config.Image}}' "$container")
if [ "$current" != "$tag" ]; then
  echo "当前 app 使用 $current，本包适用于 $tag。" >&2
  exit 1
fi
files=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$container")
project=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$container")
dir=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$container")
export COMPOSE_FILE=$(printf '%s' "$files" | tr ',' ':')
export COMPOSE_PROJECT_NAME="$project"
arch=$(docker image inspect --format '{{.Architecture}}' "$base")
sha256sum -c SHA256SUMS
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp "$kit/bin/hub-$arch" "$stage/upstream-hub"
chmod 755 "$stage/upstream-hub"
cd "$dir"
unit_dir=/etc/systemd/system
helper=/usr/local/lib/upstream-hub-update
install -d -m 755 "$helper" /var/lib/upstream-hub-update
install -m 755 "$kit/worker.sh" "$helper/worker.sh"
install -m 644 "$kit/compose.yml" "$helper/compose.yml"
install -m 644 "$kit/upstream-hub-update.socket" "$kit/upstream-hub-update@.service" "$unit_dir/"
systemctl daemon-reload
systemctl enable --now upstream-hub-update.socket
original_files=$COMPOSE_FILE
case ":$COMPOSE_FILE:" in
  *":$helper/compose.yml:"*) ;;
  *) COMPOSE_FILE="$COMPOSE_FILE:$helper/compose.yml" ;;
esac
docker compose config --quiet
backup="upstream-hub-local:before-user-monitor-$(date +%Y%m%d%H%M%S)"
docker tag "$base" "$backup"
printf 'FROM %s\nCOPY upstream-hub /usr/local/bin/upstream-hub\n' "$backup" > "$stage/Dockerfile"
docker build --pull=false -t "$tag" "$stage"
apply_image() {
  docker compose up -d --no-deps --pull never --force-recreate --wait app
}
if ! apply_image; then
  COMPOSE_FILE=$original_files
  docker tag "$backup" "$tag"
  apply_image
  exit 1
fi
echo "app 健康检查通过。请在首页查看主站监控。回退镜像 $backup"
