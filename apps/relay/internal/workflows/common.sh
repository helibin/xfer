set -Eeuo pipefail

: "${WORKDIR:?请先运行 xfer init}"

mkdir -p "$WORKDIR"/{tmp,logs,inbox,done,failed,download}

export TMPDIR="$WORKDIR/tmp"
mkdir -p "$TMPDIR"

# Always use the verified, user-local executable selected by Xfer.
qshell() { "${XFER_QSHELL:?请重新运行 xfer init}" "$@"; }

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || die "缺少命令: $1"
}

has_cmd() {
  command -v "$1" >/dev/null 2>&1
}

is_local_path_like() {
  local input="$1"
  [[ "$input" == /* || "$input" == ./* || "$input" == ../* || "$input" == ~/* ]]
}

is_explicit_registry() {
  local first="$1"
  [[ "$first" == *.* || "$first" == *:* || "$first" == "localhost" ]]
}

source_image_ref() {
  local image="$1"
  local first=""
  local rest=""

  if [[ "$image" != */* ]]; then
    echo "docker.io/library/$image"
    return 0
  fi

  first="${image%%/*}"
  rest="${image#*/}"

  if [ "$first" = "docker.io" ]; then
    echo "$image"
    return 0
  fi

  if [ "$first" = "docker" ]; then
    if [[ "$rest" == */* ]]; then
      echo "docker.io/$rest"
    else
      echo "docker.io/library/$rest"
    fi
    return 0
  fi

  if is_explicit_registry "$first"; then
    echo "$image"
    return 0
  fi

  echo "docker.io/$image"
}

mirror_image_ref() {
  local image="$1"
  local first=""
  local rest=""

  if [[ "$image" != */* ]]; then
    echo "docker/$image"
    return 0
  fi

  first="${image%%/*}"
  rest="${image#*/}"

  if [ "$first" = "docker" ]; then
    echo "$image"
    return 0
  fi

  if [ "$first" = "docker.io" ]; then
    if [[ "$rest" == library/* ]]; then
      echo "docker/${rest#library/}"
    else
      echo "docker/$rest"
    fi
    return 0
  fi

  if is_explicit_registry "$first"; then
    echo "$image"
    return 0
  fi

  echo "docker/$image"
}

image_to_path() {
  local image="$1"

  echo "$image" \
    | sed 's#@#/#g' \
    | sed 's#:#/#g'
}

calc_sha256() {
  local file="$1"

  if has_cmd sha256sum; then
    sha256sum "$file" | awk '{print $1}'
  elif has_cmd shasum; then
    shasum -a 256 "$file" | awk '{print $1}'
  else
    die "缺少 sha256sum 或 shasum"
  fi
}

verify_sha256_file() {
  local file="$1"
  local sha_file="$2"
  local expected=""
  local actual=""

  [ -f "$sha_file" ] || return 0

  log "校验 sha256: $sha_file"

  expected="$(awk '{print $1}' "$sha_file" | head -n1)"
  actual="$(calc_sha256 "$file")"

  if [ "$expected" != "$actual" ]; then
    echo "期望: $expected" >&2
    echo "实际: $actual" >&2
    die "sha256 校验失败: $file"
  fi
}

qiniu_login() {
  need_cmd qshell

  [ -n "${QINIU_AK:-}" ] || die "缺少 QINIU_AK"
  [ -n "${QINIU_SK:-}" ] || die "缺少 QINIU_SK"
  [ -n "${QINIU_ACCOUNT:-}" ] || die "缺少 QINIU_ACCOUNT"

  log "登录七牛账号: $QINIU_ACCOUNT"
  qshell account -w "$QINIU_AK" "$QINIU_SK" "$QINIU_ACCOUNT" >/dev/null
}
