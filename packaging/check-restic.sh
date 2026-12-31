#!/bin/bash
# Checks that RESTIC_SHA256 in product.env is the one restic signed for that version.
set -euo pipefail

cd "$(dirname "$0")"
source ./product.env

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
export GNUPGHOME=$WORK/gnupg
mkdir -m 700 "$GNUPGHOME"

RELEASE=https://github.com/restic/restic/releases/download/v$RESTIC_VERSION
for FILE in SHA256SUMS SHA256SUMS.asc; do
  curl -fsSL -o "$WORK/$FILE" "$RELEASE/$FILE"
done

gpg --quiet --import restic-key.asc
STATUS=$(gpg --status-fd 1 --verify "$WORK/SHA256SUMS.asc" "$WORK/SHA256SUMS" 2>/dev/null)
if ! grep -q "^\[GNUPG:\] VALIDSIG .* $RESTIC_KEY\$" <<<"$STATUS"; then
  echo "SHA256SUMS of restic $RESTIC_VERSION is not signed by $RESTIC_KEY" >&2
  exit 1
fi
if ! grep -qx "$RESTIC_SHA256  restic_${RESTIC_VERSION}_linux_amd64.bz2" "$WORK/SHA256SUMS"; then
  echo "RESTIC_SHA256 is not the signed one:" >&2
  grep linux_amd64.bz2 "$WORK/SHA256SUMS" >&2
  exit 1
fi
echo "restic $RESTIC_VERSION: signature and hash are right"
