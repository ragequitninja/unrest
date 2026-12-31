# shellcheck shell=bash disable=SC2034
source /product.env
BIN=/usr/local/sbin/$NAME
RC=/usr/local/etc/rc.d/rc.$NAME
RUN=/var/run/$NAME
BOOT=/boot/config/plugins/$NAME
PAGE=/usr/local/emhttp/plugins/$NAME
FAILED=0

# ok WHAT COMMAND... passes when the command does.
ok() {
  local what=$1
  shift
  if "$@" >/tmp/ok.out 2>&1; then
    echo "  ok    $what"
  else
    echo "  FAIL  $what"
    head -c 600 /tmp/ok.out
    FAILED=1
  fi
}

not() { ! "$@"; }
is() { [[ $1 == "$2" ]] || { printf 'got  %s\nwant %s\n' "$1" "$2"; return 1; }; }
has() { [[ $1 == *"$2"* ]] || { printf 'got  %s\nwithout %s\n' "$1" "$2"; return 1; }; }
within() { local limit=$1 start=$SECONDS; shift; "$@"; ((SECONDS - start <= limit)); }
until_ok() { local _; for _ in {1..50}; do "$@" &>/dev/null && return; sleep 0.2; done; return 1; }
