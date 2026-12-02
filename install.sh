#!/usr/bin/env bash
set -Eeuo pipefail

KIT_HOME="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [ "$#" -eq 0 ]; then
  set -- --from-source "$KIT_HOME"
fi
exec sh "$KIT_HOME/apps/web/public/install.sh" "$@"
