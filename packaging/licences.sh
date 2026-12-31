#!/bin/bash
# Prints the plugin's licence and those of everything built into the binary and the page.
set -euo pipefail

cd "$(dirname "$0")/.."
source packaging/product.env

RULE=$(printf '%.0s-' {1..78})
heading() { printf '\n%s\n%s\n%s\n\n' "$RULE" "$1" "$RULE"; }

print() {
  local name=$1 folder=$2 file found=
  for file in "$folder"/{LICEN[CS]E,COPYING,NOTICE}*; do
    [[ -f $file ]] || continue
    found=1
    heading "$name, ${file##*/}"
    cat "$file"
  done
  if [[ -z $found ]]; then
    echo "$name has no licence file in $folder" >&2
    return 1
  fi
}

cat <<EOF
$NAME, $REPO_URL
Copyright (C) 2026 $AUTHOR

This program is free software; you can redistribute it and/or modify it under
the terms of the GNU General Public License as published by the Free Software
Foundation; either version 2 of the License, or (at your option) any later
version.

This program is distributed in the hope that it will be useful, but WITHOUT ANY
WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A
PARTICULAR PURPOSE. See the GNU General Public License for more details.

The daemon, usr/local/sbin/$NAME, includes libraries under the Apache License
2.0, which version 2 doesn't allow, so that binary is distributed under
version 3. The rest of this package stays under version 2 or later.

Both versions are below, then the licences of the software it is built with.
EOF
heading "GNU General Public License, version 2"
cat LICENSE
heading "GNU General Public License, version 3"
cat packaging/gpl-3.0.txt

GO_FOLDER=$(go env GOROOT)
[[ -f $GO_FOLDER/LICENSE ]] || GO_FOLDER+=/.. # Homebrew keeps it one up
print "$(go env GOVERSION)" "$GO_FOLDER"

MODULES=$(GOOS=linux GOARCH=amd64 go list -deps \
  -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/... | sort -u)
while IFS='|' read -r NAME FOLDER; do
  print "$NAME" "$FOLDER"
done <<<"$MODULES"

# The source map names what is really in the bundle. npm's list has the build tools as well.
MAP=$(mktemp -d)
trap 'rm -rf "$MAP"' EXIT
(cd ui && npx vite build --logLevel error --sourcemap --outDir "$MAP" --emptyOutDir >&2)
PACKAGES=$(node -p 'JSON.parse(fs.readFileSync(process.argv[1])).sources.join("\n")' "$MAP/app.js.map" |
  sed -nE 's#.*/node_modules/((@[^/]+/)?[^/]+)/.*#\1#p' | sort -u)
while read -r NAME; do
  print "$NAME $(node -p 'require(process.argv[1]).version' "$PWD/ui/node_modules/$NAME/package.json")" "ui/node_modules/$NAME"
done <<<"$PACKAGES"
print "restic's logo" ui/src/restic
