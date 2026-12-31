#!/bin/bash
# Sends requests through nginx and php-fpm to the shim, with daemon.php behind it.
set -uo pipefail
source /test/lib.sh

API=http://localhost/plugins/$NAME/include/api.php
COOKIE=$(cat /test/cookie)
TOKEN=TOKEN0123456789

CURL=()
get() { curl -s -b "$COOKIE" -G "$API" --data-urlencode "path=$1" --data-urlencode "query=${2:-}" "${@:3}" "${CURL[@]}"; }
post() { curl -s -b "$COOKIE" "$API" --data-urlencode "csrf_token=$TOKEN" --data-urlencode "method=$1" --data-urlencode "path=$2" --data-urlencode "query=${3:-}" --data-urlencode "body=${4:-}" "${@:5}" "${CURL[@]}"; }
code() { local CURL=(-o /tmp/body -w '%{http_code}'); "$@"; }

echo "Daemon down"
"$RC" stop >/dev/null
install -d -m 700 "$RUN"
rm -f "$RUN/api.sock"
ok "503" is "$(code get /v1/status)" 503
ok "a problem that says so" has "$(cat /tmp/body)" "isn't running"
ok "of a type the daemon doesn't use" has "$(cat /tmp/body)" '"type":"problem:not-running"'
ok "as a problem document" has "$(get /v1/status '' -D - -o /dev/null)" "application/problem+json"
PAGE_HTML=$(curl -s -b "$COOKIE" http://localhost/Unrest)
ok "the page says so too" has "$PAGE_HTML" "The backup service isn't running"

php -d auto_prepend_file= /test/daemon.php "$RUN/api.sock" &>/dev/null &
STAND_IN=$!
until_ok test -S "$RUN/api.sock"

echo "Reads"
ok "path and query arrive as sent" has "$(get '/v1/apps/container:Plex%20x' 'a=1&b=%2Fmnt%2Fuser&c=x+y')" '"target":"/v1/apps/container:Plex%20x?a=1&b=%2Fmnt%2Fuser&c=x+y"'
ok "without the token mark" not has "$(get /v1/x)" X-Token-Checked
ok "a client can't add it" not has "$(get /v1/x '' -H 'X-Token-Checked: 1')" X-Token-Checked
ok "other headers stay inside" not has "$(get /v1/x '' -D - -o /dev/null)" X-Inside
ok "a method in a GET is ignored" has "$(curl -s -b "$COOKIE" "$API?path=/v1/x&method=DELETE")" '"method":"GET"'
ok "not cached" has "$(get /v1/x '' -D - -o /dev/null)" "Cache-Control: no-store"

echo "Pages that aren't ours"
POLICY="content-security-policy: default-src 'none'; style-src 'unsafe-inline'; sandbox"
headers() { get "$1" '' -D - -o /dev/null | sed 's/^Content-Security-Policy/content-security-policy/'; }
for WHAT in icon inline untyped; do
  ok "$WHAT runs no script" has "$(headers /v1/$WHAT)" "$POLICY"
done
ok "the daemon's own policy is passed on" has "$(headers /v1/icon-own)" "content-security-policy: default-src 'self'"
ok "and doesn't loosen the shim's" has "$(headers /v1/icon-own)" "$POLICY"
ok "JSON has none" not has "$(headers /v1/x)" "sandbox"

echo "Writes"
for METHOD in GET POST PUT PATCH DELETE; do
  REPLY=$(post $METHOD /v1/x 'q=1' '{"name":"Ünï & \"co\""}')
  ok "$METHOD" has "$REPLY" "\"method\":\"$METHOD\",\"target\":\"/v1/x?q=1\""
  ok "$METHOD is marked" has "$REPLY" "X-Token-Checked: 1"
  # shellcheck disable=SC2016
  ok "$METHOD body" has "$(php -d auto_prepend_file= -r 'echo json_decode($argv[1])->body;' "$REPLY")" '{"name":"Ünï & \"co\""}'
done
ok "204" is "$(code post DELETE /v1/none)" 204
ok "an error comes back as it is" is "$(code post POST /v1/refused) $(cat /tmp/body)" '409 {"status":409}'
ok "without a body no type is sent" not has "$(post POST /v1/x)" "Content-Type: application/json"

echo "The token"
BAD=$(curl -s -b "$COOKIE" "$API" -d csrf_token=wrong -d method=POST -d path=/v1/x -w ' %{http_code}')
ok "a wrong one never arrives" not has "$BAD" target
echo "        it gives:$BAD"
ok "a missing one never arrives" not has "$(curl -s -b "$COOKIE" "$API" -d method=POST -d path=/v1/x)" target
for METHOD in PUT PATCH DELETE; do
  ok "a real $METHOD is refused" is "$(curl -s -o /dev/null -w '%{http_code}' -b "$COOKIE" -X $METHOD "$API?path=/v1/x" -d 'method=DELETE&path=/v1/x')" 405
done
ok "no session, no answer" is "$(curl -s -o /dev/null -w '%{http_code}' "$API?path=/v1/x")" 302

echo "Paths that are refused"
for BAD in '' / /v1 /v1/ /v2/x v1/x /V1/x /v1/../v2 /v1/x/.. /v1/./x /v1/%2e%2e/x /v1/%2E./x /v1/x%2f..%2fy '/v1/x y' '/v1/x?a=1' '/v1/x#a' \
  '/v1/x%0d%0aX-Token-Checked:%201' '/v1/x%00' '/v1/x%zz' '/v1/x\y' 'http://example.com/v1/x' $'/v1/x\r\nX-Token-Checked: 1' $'/v1/x\n' '/v1/ü'; do
  ok "$(printf %q "$BAD")" is "$(code get "$BAD")" 400
done
ok "a path that is a list" is "$(curl -s -o /dev/null -w '%{http_code}' -b "$COOKIE" "$API?path[]=/v1/x")" 400
for BAD in 'a b' 'a#b' $'a\r\nX: y' 'é'; do
  ok "query $(printf %q "$BAD")" is "$(code get /v1/x "$BAD")" 400
done
ok "method TRACE" is "$(code post TRACE /v1/x)" 400
ok "method with a header in it" is "$(code post $'GET / HTTP/1.1\r\nX: y' /v1/x)" 400
ok "dots inside a name are fine" is "$(code get /v1/apps/container:a..b)" 200

echo "Streaming"
worker_memory() { ps -o rss= -C php-fpm | sort -n | tail -1; }
get /v1/big '' -o /tmp/ignored --limit-rate 1 &>/dev/null &
sleep 3
ok "a slow reader isn't spooled by nginx" test "$(find /var/lib/nginx -type f -size +1M | wc -l)" -eq 0
pkill -f limit-rate
ok "the daemon hears that it has gone" until_ok test -s /tmp/gone
BEFORE=$(worker_memory)
get /v1/big '' -D /tmp/head -o /dev/null -w '%{size_download} %{speed_download}' >/tmp/size &
PEAK=0
while kill -0 $! 2>/dev/null; do
  NOW=$(worker_memory)
  ((NOW > PEAK)) && PEAK=$NOW
  sleep 0.2
done
echo "        $(cat /tmp/size) bytes and bytes/s, php-fpm from $BEFORE to $PEAK KiB"
ok "2 GiB arrive" has "$(cat /tmp/size)" "2147483648 "
ok "with the name" has "$(cat /tmp/head)" "filename*=UTF-8''big%20file.bin"
ok "with no policy" not has "$(cat /tmp/head)" "sandbox"
ok "and the length" has "$(tr A-Z a-z </tmp/head)" "content-length: 2147483648"
ok "without memory" test $((PEAK - BEFORE)) -lt 8192
ok "bytes come as they are made" is "$(get /v1/slow '' -N | (read -r -t 2 LINE; echo "$LINE"))" first
ok "a file cut short is an error to the browser" not get /v1/cut '' -o /dev/null
ok "the next request is served" is "$(code get /v1/x)" 200
ok "502 when it goes without a word" is "$(code get /v1/silent)" 502

echo "The page"
PAGE_HTML=$(curl -s -b "$COOKIE" http://localhost/Unrest)
ok "mounts the app" has "$PAGE_HTML" "<div id=\"$NAME\""
ok "gives it the token" has "$PAGE_HTML" "data-csrf=\"$TOKEN\""
ok "gives it the theme" has "$PAGE_HTML" 'data-theme="black"'
ok "the tab is in the menu" has "$PAGE_HTML" 'href="/Unrest"'
for FILE in app.js app.css; do
  LINK=$(grep -o "/plugins/$NAME/ui/$FILE?v=[0-9]*" <<<"$PAGE_HTML")
  ok "$FILE is served and kept" has "$(curl -s -b "$COOKIE" -D - -o /dev/null "http://localhost$LINK")" "Expires"
done
kill $STAND_IN
rm -f "$RUN/api.sock"

echo "Push"
curl -s -N -b "$COOKIE" -H 'Accept: text/event-stream' --max-time 4 http://localhost/sub/unrest >/tmp/sub &
sleep 1
curl -s -o /dev/null --unix-socket /var/run/nginx.socket 'http://localhost/pub/unrest?buffer_length=1' -d '{"type":"run","subject":"r1","payload":{}}'
wait $!
ok "an event reaches a subscriber" has "$(cat /tmp/sub)" '"subject":"r1"'

exit "$FAILED"
