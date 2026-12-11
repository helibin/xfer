#!/usr/bin/env sh
set -eu

DEFAULT_RELEASE_BASE_URL="http://localhost:4173/releases"
DEFAULT_VERSION="0.2.0"
RELEASE_BASE_URL="${XFER_RELEASE_BASE_URL:-$DEFAULT_RELEASE_BASE_URL}"
VERSION="${XFER_VERSION:-$DEFAULT_VERSION}"
INSTALL_DIR="${XFER_INSTALL_DIR:-$HOME/.local/bin}"
requested_install_dir="$INSTALL_DIR"

fail() {
  printf 'xfer install: %s\n' "$*" >&2
  exit 1
}

is_xfer() {
  # Match Go's embedded main package path without running an existing executable.
  [ -f "$1" ] && [ -x "$1" ] && [ ! -L "$1" ] &&
    LC_ALL=C grep -aEq 'path[[:blank:]]+github\.com/qiniu-kit/xfer/(apps/relay|apps/xfer|cmd/xfer)$' "$1"
}

destination="$INSTALL_DIR/xfer"
check_destination() {
  if [ -e "$destination" ] || [ -L "$destination" ]; then
    is_xfer "$destination" || fail "refusing to modify an unrecognized installation: $destination"
  fi
}

source_dir=''
case "${1:-}" in
  --uninstall)
    [ "$#" -eq 1 ] || fail "usage: install.sh --uninstall"
    check_destination
    if [ -f "$destination" ]; then
      rm "$destination"
      printf 'removed %s; configuration and data kept\n' "$destination"
    else
      printf 'xfer is not installed at %s\n' "$destination"
    fi
    exit 0 ;;
  --from-source)
    [ "$#" -eq 2 ] && [ -d "$2/apps/relay" ] || fail "use the repository install.sh for source builds"
    source_dir="$2" ;;
  --help|-h)
    printf 'Usage: install.sh [--uninstall]\nXFER_INSTALL_DIR sets the bin directory; XFER_VERSION selects a release.\n'
    exit 0 ;;
  '') [ "$#" -eq 0 ] || fail "usage: install.sh [--uninstall]" ;;
  *) fail "usage: install.sh [--uninstall]" ;;
esac
check_destination

tmp=''
staged=''
trap 'if [ -n "$tmp" ]; then rm -rf "$tmp"; fi; if [ -n "$staged" ]; then rm -f "$staged"; fi' 0
trap 'exit 1' HUP INT TERM

fetch_release() {
  command -v curl >/dev/null 2>&1 || fail "curl is required"
  command -v tar >/dev/null 2>&1 || fail "tar is required"

  os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  arch="$(uname -m)"
  case "$os" in
    darwin|linux) ;;
    *) fail "unsupported operating system: $os" ;;
  esac
  case "$arch" in
    x86_64|amd64) arch="amd64" ;;
    arm64|aarch64) arch="arm64" ;;
    *) fail "unsupported architecture: $arch" ;;
  esac

  archive="xfer-${os}-${arch}.tar.gz"
  case "$VERSION" in
    ''|.|..|*[!a-zA-Z0-9._-]*) fail "invalid release version" ;;
  esac
  base="${RELEASE_BASE_URL%/}/${VERSION}"
  tmp="$(mktemp -d 2>/dev/null || mktemp -d -t xfer-install)"

  curl -fsSL "$base/$archive" -o "$tmp/$archive" || fail "release not found: $base/$archive"
  curl -fsSL "$base/$archive.sha256" -o "$tmp/$archive.sha256" || fail "release checksum not found"
  expected="$(awk 'NF {print $1; exit}' "$tmp/$archive.sha256")"
  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "$tmp/$archive")"
  elif command -v shasum >/dev/null 2>&1; then
    actual="$(shasum -a 256 "$tmp/$archive")"
  else
    fail "sha256sum or shasum is required"
  fi
  [ -n "$expected" ] && [ "$expected" = "${actual%% *}" ] || fail "checksum verification failed"
}

if [ -z "$source_dir" ]; then fetch_release; fi
mkdir -p "$INSTALL_DIR"
INSTALL_DIR="$(cd "$INSTALL_DIR" && pwd -P)"
destination="$INSTALL_DIR/xfer"
staged="$(mktemp "$INSTALL_DIR/.xfer-install.XXXXXX")"
if [ -n "$source_dir" ]; then
  (cd "$source_dir" && "${GO:-go}" build -o "$staged" ./apps/relay) || fail "source build failed"
else
  tar -xOzf "$tmp/$archive" xfer > "$staged" || fail "release archive does not contain xfer"
fi
chmod 755 "$staged"
is_xfer "$staged" || fail "invalid Xfer binary"
version_output="$("$staged" version)" || fail "Xfer binary could not run"
case "$version_output" in
  'xfer '*) ;;
  *) fail "unexpected Xfer version output" ;;
esac
if [ -z "$source_dir" ] && [ "$VERSION" != latest ]; then
  case "$version_output" in
    "xfer $VERSION "*) ;;
    *) fail "release binary does not match requested version: $VERSION" ;;
  esac
fi
check_destination
if [ -f "$destination" ] && cmp -s "$staged" "$destination"; then
  printf 'already installed at %s (%s)\n' "$destination" "$version_output"
else
  action=installed
  if [ -f "$destination" ]; then action=updated; fi
  mv -f "$staged" "$destination"
  printf '%s %s (%s)\n' "$action" "$destination" "$version_output"
fi
case ":$PATH:" in
  *":$INSTALL_DIR:"*|*":$requested_install_dir:"*) printf 'Run: xfer init\n' ;;
  *)
    # A child process cannot change its parent PATH. Only known default shell files
    # receive an idempotent line; custom bin directories and other shells stay manual.
    profile=''
    login_profile=''
    if [ "$requested_install_dir" = "$HOME/.local/bin" ]; then
      case "${SHELL:-}" in
        */zsh) if [ -z "${ZDOTDIR:-}" ]; then profile="$HOME/.zshrc"; fi ;;
        */bash)
          profile="$HOME/.bashrc"
          login_profile="$HOME/.bash_profile"
          # Bash login shells read only the first existing file in this order.
          for candidate in "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.profile"; do
            if [ -e "$candidate" ] || [ -L "$candidate" ]; then login_profile="$candidate"; break; fi
          done
          ;;
      esac
    fi
    line='export PATH="$HOME/.local/bin:$PATH" # xfer installer'
    path_saved=0
    path_complete=1
    for startup in "$profile" "$login_profile"; do
      [ -n "$startup" ] || continue
      if [ ! -L "$startup" ] && { [ ! -e "$startup" ] || [ -f "$startup" ]; }; then
        if ! grep -Fqx "$line" "$startup" 2>/dev/null; then
          if ! printf '\n%s\n' "$line" >> "$startup"; then path_complete=0; continue; fi
        fi
        path_saved=1
        printf 'PATH saved in %s\n' "$startup"
      else
        path_complete=0
      fi
    done
    if [ "$path_saved" = 1 ] && [ "$path_complete" = 1 ]; then
      printf 'Open a new interactive shell to use xfer. This terminal is unchanged.\n'
    elif [ "$path_saved" = 1 ]; then
      printf 'Some PATH configuration was saved; finish configuring your shell manually. This terminal is unchanged.\n'
    else
      printf 'PATH is missing %s; add it to your shell startup configuration. No shell file was changed.\n' "$INSTALL_DIR"
    fi
    printf 'Use now without restarting: "%s/xfer" init\n' "$INSTALL_DIR"
    ;;
esac
