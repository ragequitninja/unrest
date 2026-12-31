#!/bin/bash
# Makes the package and the .plg in dist/. The same input gives the same bytes.
# Usage: packaging/build.sh VERSION [BINARY UI_FOLDER], after make build
set -euo pipefail

cd "$(dirname "$0")/.."
source packaging/product.env

VERSION=$1
BINARY=${2:-bin/$NAME}
UI=${3:-ui/dist}
PLUGIN_URL=$REPO_URL/releases/latest/download/$NAME.plg

if [[ ! $VERSION =~ ^20[0-9]{2}\.[01][0-9]\.[0-3][0-9][a-z]?$ ]]; then
  echo "The version is a date with a letter for a second one that day, like 2026.12.29a" >&2
  exit 1
fi
if [[ -n ${RELEASE:-} ]]; then
  if grep -n '[=/>]OWNER' packaging/product.env ca_profile.xml plugins/*.xml; then
    echo "Those are placeholders" >&2
    exit 1
  fi
  if ! grep -qF "<PluginURL>$PLUGIN_URL</PluginURL>" "plugins/$NAME.xml"; then
    echo "plugins/$NAME.xml must have the PluginURL $PLUGIN_URL" >&2
    exit 1
  fi
fi

TAR=$(command -v gtar || command -v tar)
sha256() { openssl dgst -sha256 -r "$1" | cut -d' ' -f1; }

DIST=$PWD/dist
STAGE=$(mktemp -d)
trap 'rm -rf "$STAGE"' EXIT

PAGE=$STAGE/usr/local/emhttp/plugins/$NAME
mkdir -p "$DIST" "$STAGE/install" "$STAGE/usr/local/sbin" "$STAGE/usr/local/etc/rc.d" "$PAGE"

cp "$BINARY" "$STAGE/usr/local/sbin/$NAME"
cp plugin/Unrest.page "$PAGE/"
cp -R plugin/include plugin/event plugin/images "$PAGE/"
cp -R "$UI" "$PAGE/ui"
cp packaging/description.md "$PAGE/README.md"
cp plugin/rc.plugin "$STAGE/usr/local/etc/rc.d/rc.$NAME"
packaging/licences.sh >"$PAGE/LICENSES.txt"
find "$STAGE" -name .DS_Store -delete
grep -rlI '@NAME@' "$STAGE" | while read -r FILE; do
  sed "s/@NAME@/$NAME/g" "$FILE" >"$STAGE/tmp"
  cat "$STAGE/tmp" >"$FILE"
done
rm -f "$STAGE/tmp"
printf '%s: %s\n' "$NAME" "$NAME" "$NAME" "" "$NAME" "Backs up an Unraid server with restic." >"$STAGE/install/slack-desc"

find "$STAGE" -type d -exec chmod 755 {} +
find "$STAGE" -type f -exec chmod 644 {} +
chmod 755 "$STAGE/usr/local/sbin/$NAME" "$STAGE/usr/local/etc/rc.d/rc.$NAME" "$PAGE"/event/*

PACKAGE=$NAME-$VERSION-x86_64-1.txz
# The browser keeps app.js for as long as its time stays the same, so each release needs its own.
MINUTE=$(($(printf '%d' "'${VERSION:10:1}") % 96)) # none is 0, a is 1
MTIME=$(printf '%s-%s-%s 00:%02d:00Z' "${VERSION:0:4}" "${VERSION:5:2}" "${VERSION:8:2}" "$MINUTE")
"$TAR" --create --format=ustar --sort=name --mtime="$MTIME" \
  --owner=0 --group=0 --numeric-owner --directory="$STAGE" . |
  xz -9 --threads=1 >"$DIST/$PACKAGE"

RESTIC_FILE=restic_${RESTIC_VERSION}_linux_amd64.bz2
sed -e "/@CHANGES@/{
r packaging/CHANGES.md
d
}" packaging/plugin.plg.in | sed \
  -e "s|@NAME@|$NAME|g" \
  -e "s|@AUTHOR@|$AUTHOR|g" \
  -e "s|@VERSION@|$VERSION|g" \
  -e "s|@PLUGIN_URL@|$PLUGIN_URL|g" \
  -e "s|@SUPPORT_URL@|$SUPPORT_URL|g" \
  -e "s|@MIN_UNRAID@|$MIN_UNRAID|g" \
  -e "s|@PACKAGE@|$PACKAGE|g" \
  -e "s|@PACKAGE_URL@|$REPO_URL/releases/download/$VERSION/$PACKAGE|g" \
  -e "s|@PACKAGE_SHA256@|$(sha256 "$DIST/$PACKAGE")|g" \
  -e "s|@RESTIC_FILE@|$RESTIC_FILE|g" \
  -e "s|@RESTIC_VERSION@|$RESTIC_VERSION|g" \
  -e "s|@RESTIC_SHA256@|$RESTIC_SHA256|g" >"$DIST/$NAME.plg"

if grep -n '@[A-Z_0-9]*@' "$DIST/$NAME.plg"; then
  echo "Those were not filled in" >&2
  exit 1
fi
(cd "$DIST" && for FILE in "$PACKAGE" "$NAME.plg"; do echo "$(sha256 "$FILE")  $FILE"; done >SHA256SUMS)
echo "dist/$PACKAGE"
echo "dist/$NAME.plg"
