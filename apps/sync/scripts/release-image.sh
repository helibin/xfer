#!/bin/sh
set -eu
: "${REGISTRY:?DOCKER_HOST secret is required}"
: "${DOCKER_USER:?DOCKER_USER secret is required}"
: "${DOCKER_PASSWORD:?DOCKER_PASSWORD secret is required}"
: "${IMAGE_TAG:?IMAGE_TAG is required}"
case "$REGISTRY" in
  -*|*[!a-zA-Z0-9.:-]*) echo 'Registry must be a hostname with optional port, without scheme or path' >&2; exit 1 ;;
esac
case "$IMAGE_TAG" in
  dev-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
  *)
    if ! printf '%s\n' "$IMAGE_TAG" | LC_ALL=C grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
      echo 'IMAGE_TAG must be MAJOR.MINOR.PATCH or dev- followed by seven lowercase hex characters' >&2
      exit 1
    fi
    if [ "$IMAGE_TAG" != "$(cat "$(dirname "$0")/../VERSION")" ]; then
      echo 'Stable IMAGE_TAG must match VERSION' >&2
      exit 1
    fi
    ;;
esac
image="$REGISTRY/public/registry-sync:$IMAGE_TAG"
# Keep login credentials out of the runner's persistent Docker configuration.
umask 077
DOCKER_CONFIG=$(mktemp -d)
export DOCKER_CONFIG
trap 'rm -rf "$DOCKER_CONFIG"' EXIT
trap 'exit 1' HUP INT TERM
printf '%s' "$DOCKER_PASSWORD" | docker login "$REGISTRY" --username "$DOCKER_USER" --password-stdin
docker tag "${LOCAL_IMAGE:-registry-sync:1.3.1-xfer-local}" "$image"
docker push "$image"
case "$IMAGE_TAG" in
  dev-*) ;;
  *)
    # Update the floating alias only after its stable version was pushed.
    latest="$REGISTRY/public/registry-sync:latest"
    docker tag "$image" "$latest"
    docker push "$latest"
    ;;
esac
