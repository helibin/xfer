log() {
  echo "[$(date '+%F %T')] $*"
}

die() {
  echo "ERROR: $*" >&2
  exit 1
}

harbor_login() {
  need_cmd docker

  [ -n "${HARBOR_REGISTRY:-}" ] || die "缺少 HARBOR_REGISTRY"
  [ -n "${HARBOR_PROJECT:-}" ] || die "缺少 HARBOR_PROJECT"

  if [ -n "${HARBOR_USERNAME:-}" ] && [ -n "${HARBOR_PASSWORD:-}" ]; then
    log "登录 Harbor: $HARBOR_REGISTRY"
    echo "$HARBOR_PASSWORD" | docker login "$HARBOR_REGISTRY" \
      -u "$HARBOR_USERNAME" \
      --password-stdin
  else
    log "未配置 HARBOR_USERNAME / HARBOR_PASSWORD，跳过 docker login"
  fi
}

image_to_harbor_ref() {
  local image="$1"
  local mirror_ref

  mirror_ref="$(mirror_image_ref "$image")"

  if [[ "$mirror_ref" == *@* ]]; then
    die "暂不支持 digest 镜像推 Harbor，请使用 tag，例如 nginx:alpine"
  fi

  echo "${HARBOR_REGISTRY}/${HARBOR_PROJECT}/${mirror_ref}"
}

push_loaded_image_to_harbor() {
  local image="$1"
  local source_ref
  local target

  source_ref="$(source_image_ref "$image")"
  target="$(image_to_harbor_ref "$image")"

  log "源镜像: $source_ref"
  log "目标镜像: $target"

  if ! docker image inspect "$source_ref" >/dev/null 2>&1; then
    if [ "$image" != "$source_ref" ] && docker image inspect "$image" >/dev/null 2>&1; then
      log "补充 tag: $image -> $source_ref"
      docker tag "$image" "$source_ref"
    else
      die "本地 Docker 中不存在镜像: $source_ref"
    fi
  fi

  log "打 tag"
  docker tag "$source_ref" "$target"

  log "推送 Harbor"
  docker push "$target"

  echo
  echo "Harbor 推送完成:"
  echo "  $target"
}

pull_and_push_to_harbor() {
  local image="$1"
  local source_ref
  local target

  harbor_login

  source_ref="$(source_image_ref "$image")"
  target="$(image_to_harbor_ref "$image")"

  log "源镜像: $source_ref"
  log "目标镜像: $target"

  if docker image inspect "$source_ref" >/dev/null 2>&1; then
    log "本地已存在镜像: $source_ref"
  elif docker image inspect "$image" >/dev/null 2>&1; then
    log "本地已存在镜像: $image"
    log "补充 tag: $image -> $source_ref"
    docker tag "$image" "$source_ref"
  else
    log "公网拉取镜像: $source_ref"
    docker pull "$source_ref"
  fi

  log "打 tag"
  docker tag "$source_ref" "$target"

  log "推送 Harbor"
  docker push "$target"

  echo
  echo "Harbor 推送完成:"
  echo "  $target"
}

load_archive_and_push_to_harbor() {
  local archive="$1"
  local ref_file="${archive}.ref"
  local sha_file="${archive}.sha256"
  local image_ref=""
  local load_output=""

  harbor_login

  [ -f "$archive" ] || die "镜像包不存在: $archive"

  verify_sha256_file "$archive" "$sha_file"

  if [[ "$archive" == *.tar.zst || "$archive" == *.zst ]]; then
    need_cmd zstd
    log "校验 zstd 文件"
    zstd -t "$archive"

    log "解压并导入 Docker: $archive"
    load_output="$(zstd -dc "$archive" | docker load)"
  elif [[ "$archive" == *.tar ]]; then
    log "导入 Docker: $archive"
    load_output="$(docker load -i "$archive")"
  else
    die "只支持 .tar 或 .tar.zst 镜像包"
  fi

  echo "$load_output"

  if [ -f "$ref_file" ]; then
    image_ref="$(head -n1 "$ref_file")"
  else
    image_ref="$(echo "$load_output" | sed -n 's/^Loaded image: //p' | head -n1)"
  fi

  [ -n "$image_ref" ] || die "无法识别导入后的镜像名，建议保留同名 .ref 文件: ${archive}.ref"

  push_loaded_image_to_harbor "$image_ref"
}

download_image_from_qiniu() {
  local image="$1"
  local mirror_ref
  local image_path
  local object_prefix
  local download_dir
  local archive=""
  local qshell_log=""

  qiniu_login
  need_cmd qshell

  mirror_ref="$(mirror_image_ref "$image")"
  image_path="$(image_to_path "$mirror_ref")"

  object_prefix="${QINIU_PREFIX}/images/${image_path}.tar.zst"
  download_dir="${WORKDIR}/download/$(date '+%Y%m%d-%H%M%S')-$$"
  qshell_log="$download_dir/qdownload2.log"

  mkdir -p "$download_dir"

  log "从七牛下载镜像包" >&2
  log "bucket: $QINIU_BUCKET" >&2
  log "prefix: $object_prefix" >&2
  log "dest:   $download_dir" >&2
  log "日志:   $qshell_log" >&2

  if ! qshell qdownload2 \
    --bucket="$QINIU_BUCKET" \
    --dest-dir="$download_dir" \
    --prefix="$object_prefix" \
    2>&1 | tee "$qshell_log" >&2; then

    log "七牛下载失败，准备 fallback 到 docker pull" >&2
    return 1
  fi

  archive="$(find "$download_dir" -type f -name "$(basename "$object_prefix")" | head -n1)"

  if [ -z "$archive" ]; then
    log "七牛没有找到镜像包: ${QINIU_BUCKET}/${object_prefix}" >&2
    log "下载日志: $qshell_log" >&2
    return 1
  fi

  echo "$archive"
}

qiniu_image_to_harbor() {
  local image="$1"
  local source_ref
  local mirror_ref
  local archive=""

  source_ref="$(source_image_ref "$image")"
  mirror_ref="$(mirror_image_ref "$image")"

  log "镜像处理顺序: 本地 Docker -> 七牛镜像包 -> docker pull"
  log "源镜像: $source_ref"
  log "镜像目标: $mirror_ref"

  # 1. 优先使用本地规范化源镜像名
  if docker image inspect "$source_ref" >/dev/null 2>&1; then
    log "本地已存在镜像: $source_ref"
    push_loaded_image_to_harbor "$image"
    return 0
  fi

  # 2. 再检查用户输入的原始镜像名
  # 例如本地是 node:20-bookworm，但 source_ref 是 docker.io/library/node:20-bookworm
  if [ "$image" != "$source_ref" ] && docker image inspect "$image" >/dev/null 2>&1; then
    log "本地已存在镜像: $image"
    log "补充 tag: $image -> $source_ref"
    docker tag "$image" "$source_ref"

    push_loaded_image_to_harbor "$image"
    return 0
  fi

  # 3. 本地没有，再尝试七牛下载
  if archive="$(download_image_from_qiniu "$image")"; then
    log "七牛镜像包下载成功: $archive"
    load_archive_and_push_to_harbor "$archive"
    return 0
  fi

  # 4. 七牛也没有，最后 fallback 到 docker pull
  echo
  log "本地和七牛都没有可用镜像，最后尝试 docker pull 后推送 Harbor"
  pull_and_push_to_harbor "$image"
}

qiniu_images_to_harbor_from_file() {
  local list_file="$1"

  [ -f "$list_file" ] || die "镜像列表不存在: $list_file"

  grep -vE '^\s*$|^\s*#' "$list_file" | while read -r image; do
    qiniu_image_to_harbor "$image"
  done
}

auto_harbor() {
  local input="$1"

  if [[ "$input" == @* ]]; then
    qiniu_images_to_harbor_from_file "${input#@}"
    return 0
  fi

  if [ -f "$input" ]; then
    load_archive_and_push_to_harbor "$input"
    return 0
  fi

  if [ -d "$input" ]; then
    die "xfer harbor 不支持目录，请传镜像名、镜像列表或镜像包"
  fi

  if is_local_path_like "$input"; then
    die "本地镜像包不存在: $input"
  fi

  qiniu_image_to_harbor "$input"
}

show_usage() {
  cat <<EOF
用法:
  xfer harbor <镜像>
  xfer harbor @<镜像列表文件>
  xfer harbor <镜像tar包|镜像tar.zst包>

  xfer harbor pull <镜像>
  xfer harbor login

说明:
  xfer harbor <镜像>
    1. 优先从七牛下载镜像包
    2. 下载成功后校验 sha256 / zstd / docker load
    3. 推送到 Harbor
    4. 七牛没有时 fallback 到 docker pull

示例:
  xfer harbor node:20-bookworm
  xfer harbor gitea/runner:1.0.8
  xfer harbor rancher/mirrored-coredns-coredns:1.14.3
  xfer harbor registry.k8s.io/pause:3.9

  xfer harbor @/root/images.txt
  xfer harbor /root/node.tar.zst

  xfer harbor pull nginx:alpine
EOF
}

main() {
  local arg="${1:-}"

  case "$arg" in
    "")
      show_usage
      ;;
    login)
      qiniu_login
      harbor_login
      ;;
    pull)
      pull_and_push_to_harbor "${2:?缺少镜像名}"
      ;;
    harbor|push|push-harbor)
      shift
      auto_harbor "${1:?缺少镜像名、镜像列表或镜像包}"
      ;;
    help|-h|--help)
      show_usage
      ;;
    *)
      auto_harbor "$arg"
      ;;
  esac
}

main "$@"
