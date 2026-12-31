#!/bin/bash
# Installs, updates, stages, boots with and removes the .plg through the webGui's plugin manager.
set -uo pipefail
source /test/lib.sh

WWW=/srv/www
PLG=$NAME.plg
URL=http://127.0.0.1:8099/releases
FIRST=$(sed -n 's/^ *version="\(.*\)"/\1/p' "/dist/$PLG")

# release VERSION puts the built package up as that version.
release() {
  mkdir -p "$WWW/releases/download/$1" "$WWW/releases/latest/download"
  cp "/dist/$NAME-$FIRST-x86_64-1.txz" "$WWW/releases/download/$1/$NAME-$1-x86_64-1.txz"
  sed -e "s|$REPO_URL|http://127.0.0.1:8099|g" -e "s|$FIRST|$1|g" "/dist/$PLG" >"$WWW/releases/latest/download/$PLG"
}
package() { (cd /var/log/packages && echo "$NAME"-20*) | sed 's/.*\*$//'; }
on_boot() { (cd "$BOOT" && shopt -s nullglob && echo *.bz2 *.txz); }
daemon() { pgrep -f "^$BIN serve|$BIN serve$"; }
answers() { curl -s --max-time 5 --unix-socket "$RUN/api.sock" http://localhost/v1/status; }

mkdir -p "$WWW"
(cd "$WWW" && exec php -d auto_prepend_file= -S 127.0.0.1:8099 &>/tmp/www.log) &
RESTIC=restic_${RESTIC_VERSION}_linux_amd64.bz2

echo "Install"
release 2030.01.01
ok "the .plg is valid" plugin validate "$WWW/releases/latest/download/$PLG"
echo 'version="7.1.4"' >/tmp/old && cp /etc/unraid-version /tmp/now && cp /tmp/old /etc/unraid-version
ok "refused on Unraid 7.1" not plugin install "$URL/latest/download/$PLG"
ok "nothing left by that" not test -e "$BOOT"
cp /tmp/now /etc/unraid-version
BEFORE=$(stat -c '%n %a %u' / /usr /usr/local /usr/local/sbin /usr/local/emhttp /usr/local/emhttp/plugins)
ok "installs and returns" timeout 300 plugin install "$URL/latest/download/$PLG"
ok "registered" test -L "/var/log/plugins/$PLG"
ok "package is known to pkgtools" is "$(package)" "$NAME-2030.01.01-x86_64-1"
ok "on the boot device" is "$(on_boot)" "$RESTIC $NAME-2030.01.01-x86_64-1.txz"
ok "the keys are ignored by git" is "$(cat "$BOOT/.gitignore")" "secrets/"
ok "system folders keep their mode" is "$(stat -c '%n %a %u' / /usr /usr/local /usr/local/sbin /usr/local/emhttp /usr/local/emhttp/plugins)" "$BEFORE"
ok "restic runs" has "$(restic version)" "restic $RESTIC_VERSION"
ok "the socket is root's alone" is "$(stat -c '%a %U' "$RUN" | head -1)" "700 root"
ok "no placeholder is left" not grep -r '@NAME@' "$PAGE" "$RC"
ok "daemon answers" answers
ok "the same again is refused" not plugin install "$URL/latest/download/$PLG"

echo "Update"
mkdir -p "$BOOT/secrets"
echo '{"kept":true}' >"$BOOT/kept.json"
echo key >"$BOOT/secrets/key"
OLD=$(daemon)
release 2030.01.01a
ok "check finds it" has "$(plugin check "$PLG")" 2030.01.01a
ok "updates" timeout 300 plugin update "$PLG"
ok "one package" is "$(package)" "$NAME-2030.01.01a-x86_64-1"
ok "the old package is gone from the boot device" not test -e "$BOOT/$NAME-2030.01.01-x86_64-1.txz"
ok "settings and keys stay" test -s "$BOOT/kept.json" -a -s "$BOOT/secrets/key"
ok "a new daemon" not is "$(daemon)" "$OLD"
ok "it answers" answers

echo "An update that arrives damaged"
release 2030.01.02
echo x >>"$WWW/releases/download/2030.01.02/$NAME-2030.01.02-x86_64-1.txz"
OLD=$(daemon)
plugin check "$PLG" >/dev/null
ok "is refused" not plugin update "$PLG"
ok "the old one is still installed" is "$(package)" "$NAME-2030.01.01a-x86_64-1"
ok "and was never stopped" is "$(daemon)" "$OLD"
ok "and is still on the boot device" test -s "$BOOT/$NAME-2030.01.01a-x86_64-1.txz"

# What rc.local does at a boot, with no network and before emhttp has written its state.
boot() {
  "$RC" stop >/dev/null
  rm -rf "$BIN" "$RC" "$RUN" "$PAGE" /usr/local/libexec /usr/local/bin/restic /var/log/plugins/* /var/log/packages/"$NAME"-* /tmp/plugins/*
  mv /var/local/emhttp/var.ini /tmp/var.ini
  if [[ -d /boot/config/plugins-nextboot ]]; then
    mv /boot/config/plugins-nextboot/*.plg /boot/config/plugins/
    cp -R /boot/config/plugins-nextboot/"$NAME"/* "$BOOT/"
    rm -rf /boot/config/plugins-nextboot
  fi
  timeout 120 unshare -n plugin install "/boot/config/plugins/$PLG"
  local status=$?
  mv /tmp/var.ini /var/local/emhttp/var.ini
  return "$status"
}

echo "Boot with no network"
ok "installs from the boot device" boot
ok "the same version" is "$(package)" "$NAME-2030.01.01a-x86_64-1"
ok "daemon answers" answers
ok "not moved to plugins-error" not test -e "/boot/config/plugins-error/$PLG"

if grep -q plugins-nextboot /usr/local/sbin/plugin; then
  echo "Staged for an OS upgrade"
  release 2030.01.03
  plugin check "$PLG" >/dev/null
  OLD=$(daemon)
  ok "downloads" plugin download "$PLG" 7.4.1
  ok "nothing has run" is "$(daemon) $(package)" "$OLD $NAME-2030.01.01a-x86_64-1"
  ok "the staged version installs at boot" boot
  ok "it is the new one" is "$(package)" "$NAME-2030.01.03-x86_64-1"
  ok "the old package is gone" is "$(on_boot)" "$RESTIC $NAME-2030.01.03-x86_64-1.txz"
fi

echo "A daemon that can't start"
mv "$BIN" /tmp/real
printf '#!/bin/bash\necho no >&2\necho x >>/tmp/starts\nexit 3\n' >"$BIN"
chmod 755 "$BIN"
"$RC" stop >/dev/null
: >/tmp/starts
ok "start says so" not "$RC" start
ok "its last words are in the log" grep -q "$NAME: no" /var/log/syslog
ok "it isn't started over and over" test "$(wc -l </tmp/starts)" -le 5
ok "stop works while it waits" within 2 "$RC" stop
ok "nothing is left" not "$RC" status
mv /tmp/real "$BIN"
ok "starts" "$RC" start
OLD=$(daemon)
ok "a second start changes nothing" has "$("$RC" start)" "already running"
kill -KILL "$OLD"
ok "comes back after a crash" until_ok answers
ok "as another process" not is "$(daemon)" "$OLD"

echo "Events"
mv "$BIN" /tmp/real
printf '#!/bin/bash\necho "$*" >>/tmp/events\nsleep 40\n' >"$BIN"
chmod 755 "$BIN"
for EVENT in docker_started started stopping_docker stopped; do
  ok "$EVENT doesn't wait" within 1 emhttp_event $EVENT
done
ok "stopping waits 30 seconds at the most" within 32 emhttp_event stopping
ok "the daemon was told of each" is "$(grep event /tmp/events | sort | tr '\n' ' ')" "event docker_started event started event stopped event stopping event stopping_docker "
printf '#!/bin/bash\nexit 1\n' >"$BIN"
ok "stopping goes on when the daemon is down" "$PAGE/event/stopping" stopping
mv /tmp/real "$BIN"

echo "Remove"
SAID=$(plugin remove "$PLG")
ok "removes" test $? -eq 0
ok "says where the keys are" has "$SAID" "recovery keys are still in $BOOT"
ok "no daemon" not daemon
ok "nothing left in RAM" not ls -d "$BIN" "$RC" "$RUN" "$PAGE" "/usr/local/libexec/$NAME" /usr/local/bin/restic
ok "no package" is "$(package)" ""
ok "no package on the boot device" is "$(on_boot)" ""
ok "settings and keys stay" test -s "$BOOT/kept.json" -a -s "$BOOT/secrets/key" -a -s "$BOOT/.gitignore"
release 2030.01.04
ok "installing again carries on" timeout 300 plugin install "$URL/latest/download/$PLG"
ok "daemon answers" answers

exit "$FAILED"
