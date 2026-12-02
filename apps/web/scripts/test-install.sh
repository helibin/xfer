#!/usr/bin/env sh
set -eu

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' 0
trap 'exit 1' HUP INT TERM
export XFER_INSTALL_DIR="$tmp/bin space" XFER_HOME="$tmp/config"
export XFER_RELEASE_BASE_URL="file://$tmp/releases"
unset XFER_VERSION

go="${GO:-go}"
archive="xfer-$("$go" env GOHOSTOS)-$("$go" env GOHOSTARCH).tar.gz"
installer=apps/web/public/install.sh
destination="$XFER_INSTALL_DIR/xfer"
mkdir -p "$XFER_HOME" "$tmp/build"
printf 'keep\n' > "$XFER_HOME/workflow.json"

pack() {
  dir="$tmp/releases/$1"
  mkdir -p "$dir"
  CGO_ENABLED=0 "$go" build -ldflags "-X github.com/qiniu-kit/xfer/apps/xfer/internal/cli.Version=$2" -o "$tmp/build/xfer" ./apps/xfer
  tar -czf "$dir/$archive" -C "$tmp/build" xfer
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$dir/$archive" > "$dir/$archive.sha256"
  else
    shasum -a 256 "$dir/$archive" > "$dir/$archive.sha256"
  fi
}

expect_failure() {
  if "$@" > "$tmp/failure" 2>&1; then
    printf 'expected installer failure\n' >&2
    exit 1
  fi
}

pack 1.0.0 1.0.0
pack latest 1.1.0
XFER_VERSION=1.0.0 sh "$installer"
sh "$installer" | grep '^updated '
"$destination" version | grep '^xfer 1\.1\.0 '
sh "$installer" | grep '^already installed '
XFER_VERSION=1.0.0 sh "$installer" | grep '^updated '
"$destination" version | grep '^xfer 1\.0\.0 '

cp "$destination" "$tmp/previous"
mv "$tmp/releases/latest/$archive.sha256" "$tmp/checksum"
expect_failure sh "$installer"
grep 'release checksum not found' "$tmp/failure"
cmp "$tmp/previous" "$destination"
mv "$tmp/checksum" "$tmp/releases/latest/$archive.sha256"
printf 'corrupt' >> "$tmp/releases/latest/$archive"
expect_failure sh "$installer"
grep 'checksum verification failed' "$tmp/failure"
cmp "$tmp/previous" "$destination"
expect_failure env GO=false bash install.sh
cmp "$tmp/previous" "$destination"

GO="$go" bash install.sh | grep '^updated '
bash install.sh --uninstall
sh "$installer" --uninstall
test ! -e "$destination"
grep -qx keep "$XFER_HOME/workflow.json"

printf '#!/bin/sh\nexit 99\n' > "$destination"
chmod +x "$destination"
cp "$destination" "$tmp/foreign"
expect_failure sh "$installer" --uninstall
expect_failure bash install.sh
cmp "$destination" "$tmp/foreign"
mv "$destination" "$tmp/foreign-original"
ln -s "$tmp/previous" "$destination"
expect_failure sh "$installer" --uninstall
test -L "$destination"
printf 'Installer lifecycle checks passed\n'
