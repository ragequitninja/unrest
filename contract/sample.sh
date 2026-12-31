#!/bin/bash
# Makes the sample repository CONTRACT.md describes, with restic and nothing else.
# Usage, as root in an empty container, since it writes to /mnt and /boot: sample.sh FOLDER
# RESTIC_BIN is the restic to use. The recovery key is the one in KEY.
set -euo pipefail

FOLDER=$1
RESTIC=${RESTIC_BIN:-restic}
KEY='2345 6789 ABCD EFGH JKLM NPQR STUV WXYZ'

if [[ -e /mnt/user || -e /boot/config ]]; then
  echo "This is somebody's server. Run it in an empty container" >&2
  exit 1
fi

export TZ=UTC RESTIC_REPOSITORY=$FOLDER RESTIC_PASSWORD_FILE
RESTIC_PASSWORD_FILE=$(mktemp)
echo "$KEY" >"$RESTIC_PASSWORD_FILE"

# file PATH DATE TEXT
file() {
  mkdir -p "${1%/*}"
  printf '%s\n' "$3" >"$1"
  touch -d "$2" "$1"
}

folder_tag() { echo "folder:$(printf %s "$1" | sha256sum | cut -c1-16)"; }

# snapshot HOST TIME TAGS PATH...
snapshot() {
  "$RESTIC" backup --quiet --no-cache --retry-lock 5m --host "$1" --time "$2" --tag "$3" "${@:4}"
}

SETTINGS=(/boot /etc/libvirt/qemu /var/lib/docker/unraid-autostart)
BUILT=/var/lib/unrest/apps
TEMPLATES=/boot/config/plugins/dockerMan/templates-user
PLEX=(/mnt/user/appdata/plex "$TEMPLATES/my-plex.xml" "$BUILT/plex")
PAPERLESS=(/mnt/user/appdata/paperless /boot/config/plugins/compose.manager/projects/paperless "$BUILT/paperless")

# What the first server, "tower", and the second, "attic", hold on the first day.
file /boot/config/ident.cfg '2026-01-02 10:00' 'NAME="Tower"'
file /boot/config/go '2026-01-02 10:00' '/usr/local/sbin/emhttp'
file /boot/config/shares/Documents.cfg '2026-01-02 10:00' 'shareUseCache="yes"'
file /etc/libvirt/qemu/debian.xml '2026-01-03 10:00' '<domain type="kvm"><name>debian</name></domain>'
file /var/lib/docker/unraid-autostart '2026-01-03 10:00' 'plex 0'
file $TEMPLATES/my-plex.xml '2026-01-03 10:00' '<Container version="2"><Name>plex</Name><Repository>lscr.io/linuxserver/plex:latest</Repository></Container>'
file /mnt/user/appdata/plex/Preferences.xml '2026-01-03 10:00' '<Preferences FriendlyName="Tower"/>'
file /mnt/user/appdata/plex/Library/library.db '2026-01-09 22:00' 'films 12'
file /mnt/user/Documents/letters/bank.txt '2026-01-04 10:00' 'Dear bank,'
file /mnt/user/Documents/notes.txt '2026-01-04 10:00' 'One'
file /mnt/user/Documents/'Ünïcode name.txt' '2026-01-04 10:00' 'A name that is not ASCII'
file /mnt/user/Documents/old.txt '2026-01-04 10:00' 'Gone on the second day'
file /mnt/cache/projects/plan.md '2026-01-05 10:00' '# Plan'
file $BUILT/plex/inspect.json '2026-01-10 03:00' '[{"Name":"/plex","Config":{"Image":"lscr.io/linuxserver/plex:latest"}}]'
file $BUILT/plex/app.json '2026-01-10 03:00' '{
  "version": 1,
  "os": "unraid",
  "os_version": "7.4.1",
  "kind": "dockerman",
  "name": "plex",
  "image": "lscr.io/linuxserver/plex:latest",
  "webui": "http://[IP]:[PORT:32400]/web",
  "autostart": true,
  "autostart_wait": 0,
  "running": true,
  "template": "/boot/config/plugins/dockerMan/templates-user/my-plex.xml",
  "parts": [
    {"kind": "folder", "path": "/mnt/user/appdata/plex", "target": "/config", "included": true},
    {"kind": "files", "path": "/mnt/user/Media", "target": "/media", "included": false}
  ]
}'
file /mnt/user/appdata/paperless/db.sqlite3 '2026-01-09 21:00' 'documents 40'
file /boot/config/plugins/compose.manager/projects/paperless/docker-compose.yml '2026-01-03 10:00' 'services:
  webserver:
    image: ghcr.io/paperless-ngx/paperless-ngx:latest
    volumes: [/mnt/user/appdata/paperless:/usr/src/paperless/data]'
file $BUILT/paperless/inspect.json '2026-01-10 04:00' '[{"Name":"/paperless-webserver-1","Config":{"Image":"ghcr.io/paperless-ngx/paperless-ngx:latest"}}]'
file $BUILT/paperless/app.json '2026-01-10 04:00' '{
  "version": 1,
  "os": "unraid",
  "os_version": "7.2.0",
  "kind": "compose",
  "name": "paperless",
  "image": "ghcr.io/paperless-ngx/paperless-ngx:latest",
  "autostart": false,
  "autostart_wait": 0,
  "running": true,
  "project_dir": "/boot/config/plugins/compose.manager/projects/paperless",
  "parts": [
    {"kind": "folder", "path": "/mnt/user/appdata/paperless", "target": "/usr/src/paperless/data", "included": true}
  ]
}'
file /srv/system/settings.json '2026-01-02 10:00' '{"name":"cellar"}'
file /srv/photos/2025/beach.jpg '2025-08-01 12:00' 'not really a picture'

run() {
  local day=$1
  snapshot tower-m3xe "$day 03:00:00" backup:nightly-k7qd,unraid:settings,"$(folder_tag /boot)" "${SETTINGS[@]}"
  snapshot tower-m3xe "$day 03:00:00" backup:nightly-k7qd,app:container:plex "${PLEX[@]}"
  snapshot tower-m3xe "$day 03:00:00" backup:nightly-k7qd,"$(folder_tag /mnt/user/Documents)" /mnt/user/Documents
  snapshot tower-m3xe "$day 05:30:00" backup:projects-x2fm,"$(folder_tag /mnt/cache/projects)" /mnt/cache/projects
  snapshot attic-p5rn "$day 04:00:00" backup:nightly-b6wz,app:paperless "${PAPERLESS[@]}"
  snapshot attic-p5rn "$day 04:00:00" backup:nightly-b6wz,"$(folder_tag /mnt/user/Documents)" /mnt/user/Documents
  snapshot cellar "$day 02:00:00" backup:home,system /srv/system
  snapshot cellar "$day 02:00:00" backup:home,"$(folder_tag /srv/photos)" /srv/photos
}

"$RESTIC" init --quiet --no-cache --repository-version 2
run 2026-01-10

file /mnt/user/Documents/notes.txt '2026-01-10 18:00' 'One, two'
file /mnt/user/Documents/letters/landlord.txt '2026-01-10 18:00' 'Dear landlord,'
rm /mnt/user/Documents/old.txt
file /mnt/user/appdata/plex/Library/library.db '2026-01-10 22:00' 'films 13'
file /boot/config/shares/Media.cfg '2026-01-10 19:00' 'shareUseCache="no"'
file /srv/photos/2026/snow.jpg '2026-01-10 12:00' 'nor is this one'
run 2026-01-11

rm "$RESTIC_PASSWORD_FILE"
