log() {
  echo "[$(date '+%F %T')] $*" >&2
}

die() {
  echo "ERROR: $*" >&2
  exit 1
}

make_download_dir() {
  local dest="${1:-}"

  if [ -n "$dest" ]; then
    if [[ "$dest" != /* ]]; then
      dest="$PWD/${dest#./}"
    fi
    mkdir -p "$dest"
    echo "$dest"
    return 0
  fi

  dest="${WORKDIR}/download/$(date '+%Y%m%d-%H%M%S')-$$"
  mkdir -p "$dest"
  echo "$dest"
}

download_prefix_from_qiniu() {
  local prefix="$1"
  local dest="${2:-}"
  local download_dir
  local qshell_log

  qiniu_login
  need_cmd qshell

  download_dir="$(make_download_dir "$dest")"
  qshell_log="$download_dir/qdownload2.log"

  log "从七牛下载"
  log "bucket: $QINIU_BUCKET"
  log "prefix: $prefix"
  log "dest:   $download_dir"
  log "日志:   $qshell_log"

  qshell qdownload2 \
    --bucket="$QINIU_BUCKET" \
    --dest-dir="$download_dir" \
    --prefix="$prefix" \
    2>&1 | tee "$qshell_log" >&2

  echo "$download_dir"
}

download_image_from_qiniu() {
  local image="$1"
  local dest="${2:-}"
  local mirror_ref
  local image_path
  local object_prefix
  local download_dir
  local archive=""
  local sha_file=""

  mirror_ref="$(mirror_image_ref "$image")"
  image_path="$(image_to_path "$mirror_ref")"
  object_prefix="${QINIU_PREFIX}/images/${image_path}.tar.zst"

  log "镜像: $image"
  log "镜像目标: $mirror_ref"

  download_dir="$(download_prefix_from_qiniu "$object_prefix" "$dest")"
  archive="$(find "$download_dir" -type f -name "$(basename "$object_prefix")" | head -n1)"

  if [ -z "$archive" ]; then
    die "七牛没有找到镜像包: ${QINIU_BUCKET}/${object_prefix}"
  fi

  sha_file="${archive}.sha256"
  verify_sha256_file "$archive" "$sha_file"

  if [[ "$archive" == *.zst ]]; then
    need_cmd zstd
    log "校验 zstd 文件: $archive"
    zstd -t "$archive"
  fi

  echo
  echo "下载完成:"
  echo "  image:  $mirror_ref"
  echo "  dir:    $download_dir"
  echo "  file:   $archive"
  [ -f "${archive}.ref" ] && echo "  ref:    ${archive}.ref"
  [ -f "${archive}.sha256" ] && echo "  sha:    ${archive}.sha256"
}

download_images_from_file() {
  local list_file="$1"
  local dest="${2:-}"

  [ -f "$list_file" ] || die "镜像列表不存在: $list_file"

  grep -vE '^\s*$|^\s*#' "$list_file" | while read -r image; do
    download_image_from_qiniu "$image" "$dest"
  done
}

show_usage() {
  cat <<EOF
用法:
  xfer download <镜像> [下载目录]
  xfer download @<镜像列表文件> [下载目录]
  xfer download prefix <七牛对象前缀> [下载目录]
  xfer download login

说明:
  xfer download <镜像>
    按 xfer upload 的镜像映射规则下载七牛中的镜像包、.ref、.sha256。

示例:
  xfer download nginx:alpine
  xfer download goharbor/harbor-core:v2.12.4 ./data/download/manual
  xfer download registry.k8s.io/pause:3.9

  xfer download @/root/images.txt ./data/download/images
  xfer download prefix ovlb/mirror/images/docker/nginx/
EOF
}

main() {
  local arg="${1:-}"

  case "$arg" in
    "")
      show_usage
      ;;
    login|init)
      qiniu_login
      qshell buckets || true
      ;;
    prefix|object|objects)
      download_prefix_from_qiniu "${2:?缺少七牛对象前缀}" "${3:-}"
      ;;
    help|-h|--help)
      show_usage
      ;;
    @*)
      download_images_from_file "${arg#@}" "${2:-}"
      ;;
    *)
      download_image_from_qiniu "$arg" "${2:-}"
      ;;
  esac
}

main "$@"
