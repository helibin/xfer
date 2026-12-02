#!/usr/bin/env sh
set -eu

base="${XFER_RELEASE_BASE_URL:-http://localhost:4173/releases}"
escaped_base=$(printf '%s' "${base%/}" | sed 's/[\\&|]/\\&/g')
sed "s|DEFAULT_RELEASE_BASE_URL=\"[^\"]*\"|DEFAULT_RELEASE_BASE_URL=\"$escaped_base\"|" public/install.sh > dist/install.sh
chmod +x dist/install.sh
