#!/bin/bash
# Tests the built package in a container made to look like a server: the webGui's own PHP, nginx
# locations and plugin manager, and Slackware's pkgtools.
# Usage: packaging/test/run.sh WEBGUI_FOLDER UNRAID_VERSION PHP_VERSION
# WEBGUI_FOLDER is a checkout of github.com/unraid/webgui at that version. dist/ holds the package.
#
# On a machine that isn't x86-64, QEMU runs the daemon and restic. Before version 10 it crashes them at
# random. Get a newer one with
#   docker run --rm --privileged tonistiigi/binfmt --install amd64
# or set GOGC=off, which avoids it for the daemon.
set -euo pipefail

WEBGUI=$(cd "$1" && pwd)
UNRAID=$2
PHP=$3
cd "$(dirname "$0")/../.."
source packaging/product.env

BOX=$NAME-test-$$
SLACK=$BOX-slackware
trap 'docker rm -f "$BOX" "$SLACK" >/dev/null 2>&1 || true' EXIT

docker run -d --name "$BOX" --privileged -e GOGC "php:$PHP-fpm" sleep infinity >/dev/null
docker create --name "$SLACK" --platform linux/amd64 vbatts/slackware:15.0 true >/dev/null
for TOOL in installpkg removepkg upgradepkg; do
  docker cp -q "$SLACK:/sbin/$TOOL" - | docker cp -q - "$BOX:/sbin/"
done

docker exec "$BOX" mkdir -p /webgui /dist
COPYFILE_DISABLE=1 tar -C "$WEBGUI" -cf - emhttp etc sbin | docker exec -i "$BOX" tar -C /webgui --no-same-owner -xf - 2>/dev/null
COPYFILE_DISABLE=1 tar -C packaging -cf - test product.env | docker exec -i "$BOX" tar -C / -xf - 2>/dev/null
COPYFILE_DISABLE=1 tar -C dist -cf - . | docker exec -i "$BOX" tar -C /dist -xf - 2>/dev/null

docker exec "$BOX" bash /test/server.sh "$UNRAID"
FAILED=0
docker exec "$BOX" bash /test/plg.sh || FAILED=1
docker exec "$BOX" bash /test/shim.sh || FAILED=1
exit $FAILED
