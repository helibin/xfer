#!/bin/sh
# Run acceptance beside the daemon, with identical container/host filesystem paths.
set -eu
: "${CI_IMAGE:?CI_IMAGE must be a pinned Harbor image}"
: "${LOCAL_IMAGE:?LOCAL_IMAGE must be unique to this job}"
: "${ZOT_TEST_IMAGE:?ZOT_TEST_IMAGE is required}"
volume=
container=
archive=
cleanup() {
    status=$?
    trap - EXIT
    if [ -n "$container" ]; then
        (mkdir -p artifacts && docker cp "$container:$work/artifacts/." artifacts/) || status=1
        docker rm -f "$container" >/dev/null || status=1
    fi
    if [ -n "$archive" ]; then rm -f "$archive" || status=1; fi
    if [ -n "$volume" ]; then
        docker volume rm "$volume" >/dev/null || status=1
    fi
    exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
volume=$(docker volume create --label registry-sync.ci=true)
work=$(docker volume inspect --format '{{.Mountpoint}}' "$volume")
# Bind paths used by the existing E2E tests must also exist on the daemon host.
case "$work" in /*) ;; *) echo 'Docker volume has no absolute local mountpoint' >&2; exit 1 ;; esac
container=$(docker create --network host --user 0:0 \
    --mount "type=volume,source=$volume,target=$work" \
    --mount type=bind,source=/var/run/docker.sock,target=/var/run/docker.sock \
    --workdir "$work" \
    -e LOCAL_IMAGE -e "REGISTRY_SYNC_TEST_IMAGE=$LOCAL_IMAGE" \
    -e "BUILD_IMAGE=$CI_IMAGE" -e ZOT_TEST_IMAGE \
    -e HTTP_PROXY -e HTTPS_PROXY -e "NO_PROXY=${NO_PROXY:-127.0.0.1,localhost}" \
    "$CI_IMAGE" sh -ec '
        mkdir -p artifacts/tmp
        export TMPDIR="$PWD/artifacts/tmp"
        make test-e2e
        make image
        python3 tests/e2e/container.py
    ')
# Exclude .git, ignored local secrets and artifacts; also supports local uncommitted validation.
archive=$(mktemp)
python3 - "$archive" <<'PY_ARCHIVE'
import subprocess, sys, tarfile
files = subprocess.check_output(["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"])
with tarfile.open(sys.argv[1], "w") as archive:
    for path in filter(None, files.decode().split("\0")):
        archive.add(path, arcname=path, recursive=False)
PY_ARCHIVE
docker cp - "$container:$work" < "$archive"
docker start -a "$container"
status=$(docker inspect --format '{{.State.ExitCode}}' "$container")
exit "$status"
