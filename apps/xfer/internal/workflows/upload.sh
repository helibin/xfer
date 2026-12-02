log() {
  echo "[$(date '+%F %T')] $*"
}

die() {
  echo "ERROR: $*" >&2
  exit 1
}

write_sha256_file() {
  local file="$1"
  local sha_file="$2"
  local dir
  local base

  dir="$(dirname "$file")"
  base="$(basename "$file")"

  if has_cmd sha256sum; then
    (
      cd "$dir"
      sha256sum "$base" > "$(basename "$sha_file")"
    )
  elif has_cmd shasum; then
    (
      cd "$dir"
      shasum -a 256 "$base" > "$(basename "$sha_file")"
    )
  else
    die "缺少 sha256sum 或 shasum"
  fi
}

upload_dir_to_qiniu() {
  local src_dir="$1"
  local key_prefix="$2"
  local ts
  ts="$(date '+%Y%m%d-%H%M%S')-$$-${RANDOM}"
  local failure_list="$WORKDIR/logs/failure-${ts}.txt"

  [ -d "$src_dir" ] || die "目录不存在: $src_dir"

  local overwrite_args=()
  if [ "${OVERWRITE:-0}" = "1" ]; then
    overwrite_args+=(--overwrite)
  fi

  log "上传目录: $src_dir"
  log "七牛路径: ${QINIU_BUCKET}/${key_prefix%/}/"

  if ! qshell qupload2 \
    --src-dir="$src_dir" \
    --bucket="$QINIU_BUCKET" \
    --key-prefix="${key_prefix%/}/" \
    --thread-count="${THREAD_COUNT:-4}" \
    --rescan-local \
    --success-list="$WORKDIR/logs/success-${ts}.txt" \
    --failure-list="$failure_list" \
    ${overwrite_args[@]+"${overwrite_args[@]}"}; then
    return 1
  fi
  if [ -s "$failure_list" ]; then
    log "存在上传失败的对象，保留本地产物: $failure_list" >&2
    return 1
  fi
}

upload_file_to_qiniu() {
  local file="$1"
  local key_prefix="${2:-$QINIU_PREFIX/files/$(date '+%Y%m%d')}"
  local tmp_dir

  [ -f "$file" ] || die "文件不存在: $file"

  tmp_dir="$WORKDIR/tmp/file-$(date '+%Y%m%d-%H%M%S')-$$"
  mkdir -p "$tmp_dir"

  cp -a "$file" "$tmp_dir/"

  upload_dir_to_qiniu "$tmp_dir" "$key_prefix"

  if [ "${DELETE_LOCAL_AFTER_UPLOAD:-1}" = "1" ]; then
    rm -rf "$tmp_dir"
  fi
}

upload_plain_dir_to_qiniu() {
  local dir="$1"
  local key_prefix="${2:-$QINIU_PREFIX/files/$(date '+%Y%m%d')}"

  upload_dir_to_qiniu "$dir" "$key_prefix"
}

upload_image_to_qiniu() {
  need_cmd docker
  need_cmd zstd
  need_cmd tar

  local image="$1"
  local source_ref
  local mirror_ref
  local image_path
  local tmp_dir
  local archive
  local raw_tar
  local ref_file
  local sha_file
  local pulled_id=""

  source_ref="$(source_image_ref "$image")"
  mirror_ref="$(mirror_image_ref "$image")"
  image_path="$(image_to_path "$mirror_ref")"

  tmp_dir="$WORKDIR/tmp/image-$(date '+%Y%m%d-%H%M%S')-$$"
  mkdir -p "$tmp_dir/$(dirname "$image_path")"

  archive="$tmp_dir/${image_path}.tar.zst"
  raw_tar="${archive%.zst}"
  ref_file="${archive}.ref"
  sha_file="${archive}.sha256"

  log "源镜像: $source_ref"
  log "镜像目标: $mirror_ref"

  if docker image inspect "$source_ref" >/dev/null 2>&1; then
    log "本地已存在镜像: $source_ref"
  elif docker image inspect "$image" >/dev/null 2>&1; then
    log "本地已存在镜像: $image"
    log "补充 tag: $image -> $source_ref"
    docker tag "$image" "$source_ref"
  else
    log "本地不存在，开始拉取镜像: $source_ref"
    docker pull "$source_ref"
    pulled_id="$(docker image inspect --format '{{.Id}}' "$source_ref" 2>/dev/null || true)"
  fi

  log "导出镜像 tar: $raw_tar"
  docker save -o "$raw_tar" "$source_ref"

  log "检查 tar 文件大小"
  ls -lh "$raw_tar"

  log "校验 tar 结构"
  tar -tf "$raw_tar" >/dev/null

  log "本地验证 docker load: $raw_tar"
  docker load -i "$raw_tar" >/dev/null

  log "压缩镜像包: $archive"
  zstd "-${ZSTD_LEVEL:-15}" -T0 -f "$raw_tar" -o "$archive"

  log "校验 zstd 文件"
  zstd -t "$archive"

  log "验证压缩包可 docker load"
  zstd -dc "$archive" | docker load >/dev/null

  echo "$image" > "$ref_file"
  write_sha256_file "$archive" "$sha_file"

  log "检查最终文件大小"
  ls -lh "$archive" "$ref_file" "$sha_file"

  rm -f "$raw_tar"

  log "上传镜像包到七牛"
  upload_dir_to_qiniu "$tmp_dir" "$QINIU_PREFIX/images"

  echo
  echo "七牛上传完成:"
  echo "  source: $source_ref"
  echo "  image:  $mirror_ref"
  echo "  object: ${QINIU_PREFIX}/images/${image_path}.tar.zst"
  echo "  ref:    ${QINIU_PREFIX}/images/${image_path}.tar.zst.ref"
  echo "  sha:    ${QINIU_PREFIX}/images/${image_path}.tar.zst.sha256"

  if [ "${DELETE_LOCAL_AFTER_UPLOAD:-1}" = "1" ]; then
    rm -rf "$tmp_dir"
    if [ -n "$pulled_id" ] && [ "$(docker image inspect --format '{{.Id}}' "$source_ref" 2>/dev/null)" = "$pulled_id" ]; then
      if ! docker image rm --no-prune "$source_ref"; then
        log "上传已成功，无法清理本次拉取的镜像，已保留: $source_ref" >&2
      fi
    fi
  else
    echo
    echo "本地临时目录已保留:"
    echo "  $tmp_dir"
  fi
}

upload_images_from_file() {
  local list_file="$1"

  [ -f "$list_file" ] || die "镜像列表不存在: $list_file"

  grep -vE '^\s*$|^\s*#' "$list_file" | while read -r image; do
    upload_image_to_qiniu "$image"
  done
}

delete_prefix() {
  local prefix="$1"
  local ts
  local raw_list_file
  local list_file

  ts="$(date '+%Y%m%d-%H%M%S')"
  raw_list_file="$WORKDIR/logs/delete-raw-${ts}.txt"
  list_file="$WORKDIR/logs/delete-${ts}.txt"

  qiniu_login

  log "列出七牛前缀: $prefix"

  qshell listbucket2 "$QINIU_BUCKET" \
    --show-fields Key \
    --prefix "$prefix" \
    -o "$raw_list_file"

  grep -vE '^\s*$|^Key$' "$raw_list_file" > "$list_file"

  if [ ! -s "$list_file" ]; then
    log "没有匹配对象，无需删除"
    return 0
  fi

  echo
  echo "准备删除以下七牛对象："
  cat "$list_file"
  echo

  log "批量删除七牛对象"
  qshell batchdelete --force "$QINIU_BUCKET" -i "$list_file"
}

auto_upload() {
  local input="$1"
  local key_prefix="${2:-}"

  qiniu_login

  if [[ "$input" == @* ]]; then
    upload_images_from_file "${input#@}"
    return 0
  fi

  if [ -d "$input" ]; then
    log "自动识别为目录: $input"
    upload_plain_dir_to_qiniu "$input" "${key_prefix:-$QINIU_PREFIX/files/$(date '+%Y%m%d')}"
    return 0
  fi

  if [ -f "$input" ]; then
    log "自动识别为文件: $input"
    upload_file_to_qiniu "$input" "${key_prefix:-$QINIU_PREFIX/files/$(date '+%Y%m%d')}"
    return 0
  fi

  if is_local_path_like "$input"; then
    die "本地文件或目录不存在: $input"
  fi

  log "自动识别为镜像: $input"
  upload_image_to_qiniu "$input"
}

show_usage() {
  cat <<EOF
用法:
  xfer upload init
  xfer upload <文件|目录|镜像> [七牛前缀]
  xfer upload @<镜像列表文件>
  xfer upload delete-prefix <七牛对象前缀>

示例:
  xfer upload init

  xfer upload /root/a.zip
  xfer upload /root/a.zip mirror/files/manual

  xfer upload /root/release
  xfer upload /root/release mirror/files/release

  xfer upload nginx:alpine
  xfer upload node:20-bookworm
  xfer upload gitea/runner:1.0.8
  xfer upload rancher/mirrored-coredns-coredns:1.14.3
  xfer upload registry.k8s.io/pause:3.9

  xfer upload @/root/images.txt

  xfer upload delete-prefix mirror/images/docker/node/
EOF
}

main() {
  local arg="${1:-}"

  case "$arg" in
    "")
      show_usage
      ;;
    init|login)
      qiniu_login
      qshell buckets || true
      ;;
    delete-prefix)
      delete_prefix "${2:?缺少七牛对象前缀}"
      ;;
    help|-h|--help)
      show_usage
      ;;
    *)
      auto_upload "$arg" "${2:-}"
      ;;
  esac
}

main "$@"
