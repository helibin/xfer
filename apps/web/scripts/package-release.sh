#!/usr/bin/env sh
set -eu

version="${VERSION:-}"
case "$version" in
  ''|[!0-9]*|*[!a-zA-Z0-9._-]*) printf 'Set VERSION to a release version, e.g. 0.1.0-preview.1\n' >&2; exit 2 ;;
esac

go="${GO:-go}"
os="$("$go" env GOOS)"
arch="$("$go" env GOARCH)"
case "$os/$arch" in
  darwin/amd64|darwin/arm64|linux/amd64|linux/arm64) ;;
  *) printf 'Unsupported release platform: %s/%s\n' "$os" "$arch" >&2; exit 2 ;;
esac

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' 0
trap 'exit 1' HUP INT TERM
archive="xfer-$os-$arch.tar.gz"
CGO_ENABLED=0 "$go" build -trimpath -ldflags "-X github.com/qiniu-kit/xfer/apps/xfer/internal/cli.Version=$version" -o "$tmp/xfer" ./apps/xfer
tar -czf "$tmp/$archive" -C "$tmp" xfer
(
  cd "$tmp"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$archive"
  else
    shasum -a 256 "$archive"
  fi > "$archive.sha256"
)
for dir in "dist/releases/$version" dist/releases/latest; do
  mkdir -p "$dir"
  cp "$tmp/$archive" "$tmp/$archive.sha256" "$dir/"
done
