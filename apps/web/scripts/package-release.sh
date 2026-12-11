#!/usr/bin/env sh
set -eu

version="${VERSION:-}"
case "$version" in
  ''|[!0-9]*|*[!a-zA-Z0-9._-]*) printf 'Set VERSION to a release version, e.g. 0.1.0-preview.1\n' >&2; exit 2 ;;
esac

go="${GO:-go}"
platforms="${PLATFORMS:-$("$go" env GOOS)/$("$go" env GOARCH)}"
commit="$(git -C "$(dirname "$0")/../../.." rev-parse HEAD)"
build_time="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
release_dir="${XFER_RELEASE_DIR:-dist/releases}"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' 0
trap 'exit 1' HUP INT TERM
for platform in $platforms; do
  case "$platform" in
    darwin/amd64|darwin/arm64|linux/amd64|linux/arm64) ;;
    *) printf 'Unsupported release platform: %s\n' "$platform" >&2; exit 2 ;;
  esac
done
for platform in $platforms; do
os="${platform%/*}"
arch="${platform#*/}"
archive="xfer-$os-$arch.tar.gz"
GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 "$go" build -trimpath -ldflags "-X github.com/qiniu-kit/xfer/apps/relay/internal/cli.Version=$version -X github.com/qiniu-kit/xfer/apps/relay/internal/cli.Commit=$commit -X github.com/qiniu-kit/xfer/apps/relay/internal/cli.BuildTime=$build_time" -o "$tmp/xfer" ./apps/relay
printf '{"version":"%s","commit":"%s","buildTime":"%s","os":"%s","arch":"%s"}\n' "$version" "$commit" "$build_time" "$os" "$arch" > "$tmp/release.json"
COPYFILE_DISABLE=1 tar -czf "$tmp/$archive" -C "$tmp" xfer release.json
(
  cd "$tmp"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$archive"
  else
    shasum -a 256 "$archive"
  fi > "$archive.sha256"
)
for dir in "$release_dir/$version" "$release_dir/latest"; do
  mkdir -p "$dir"
  cp "$tmp/$archive" "$tmp/$archive.sha256" "$dir/"
done
done
