#!/bin/bash
# Turns a php-fpm container into the parts of a server the plugin touches.
# Usage: server.sh UNRAID_VERSION
set -euo pipefail

VERSION=$1
export DEBIAN_FRONTEND=noninteractive
apt-get -qq update
apt-get -qq install -y nginx libnginx-mod-nchan wget bzip2 xz-utils procps bsdutils >/dev/null 2>&1

ln -sf bash /bin/sh
mkdir -p /var/lib/pkgtools/{packages,scripts,removed_packages,removed_scripts,setup} /var/log/plugins /tmp/plugins
ln -s /var/lib/pkgtools/packages /var/log/packages
ln -s /var/lib/pkgtools/scripts /var/log/scripts

cp -a /webgui/emhttp /usr/local/emhttp
mkdir -p /var/local/emhttp /boot/config/plugins/dynamix /mnt/user
cp -a /webgui/sbin/{emhttp_event,plugin} /usr/local/sbin/
ln -sf /usr/local/bin/php /usr/bin/php
printf '#!/bin/sh\n' >/usr/local/sbin/update_cron
chmod 755 /usr/local/sbin/update_cron
ln -sf /usr/share/zoneinfo/Etc/UTC /etc/localtime

echo "version=\"$VERSION\"" >/etc/unraid-version
cat >/var/local/emhttp/var.ini <<EOF
version="$VERSION"
NAME="Tower"
csrf_token="TOKEN0123456789"
fsState="Started"
regBuildTime="1790000000"
EOF

cat >/var/local/emhttp/network.ini <<EOF
[eth0]
IPADDR:0="127.0.0.1"
EOF
cat >/var/local/emhttp/disks.ini <<EOF
["flash"]
name="flash"
type="Flash"
status="DISK_OK"
EOF
printf '[display]\ntheme="black"\n' >/boot/config/plugins/dynamix/dynamix.cfg

# The header comes from Unraid Connect's plugin, which isn't in the webGui's repository.
mkdir -p /usr/local/emhttp/plugins/dynamix.my.servers/include
cd /usr/local/emhttp/plugins/dynamix.my.servers/include
echo '<?php class ServerState { function getServerStateJsonForHtmlAttr() { return "{}"; } }' >state.php
touch myservers1.php myservers2.php
cd /
touch /var/local/emhttp/{devs,users,shares,sec,sec_nfs}.ini

# logger has no syslog to talk to here.
cat >/usr/local/bin/logger <<'EOF'
#!/bin/bash
TAG=
while [[ $1 == -* ]]; do
  [[ $1 == -t ]] && { TAG=$2; shift; }
  shift
  [[ $1 == -- ]] && { shift; break; }
done
if (($#)); then echo "$TAG: $*" >>/var/log/syslog; else sed -u "s/^/$TAG: /" >>/var/log/syslog; fi
EOF
chmod 755 /usr/local/bin/logger
touch /var/log/syslog

cat >/usr/local/etc/php/conf.d/unraid.ini <<EOF
short_open_tag=On
auto_prepend_file=/usr/local/emhttp/webGui/include/local_prepend.php
output_buffering=4096
session.save_path=/tmp/sessions
EOF
cat >/usr/local/etc/php-fpm.d/zz-unraid.conf <<EOF
[www]
user=root
group=root
listen=/var/run/php-fpm.sock
pm=static
pm.max_children=4
EOF
rm -f /usr/local/etc/php-fpm.d/zz-docker.conf
php-fpm --allow-to-run-as-root --daemonize

# The locations are the webGui's. nginx.conf isn't in its repository, so this one is written from what they need.
eval "$(sed -n '/^build_locations(){/,/^}/p' /webgui/etc/rc.d/rc.nginx)"
mkdir -p /etc/nginx/conf.d
LOCATIONS=/etc/nginx/conf.d/locations.conf START_PAGE=Main build_locations
cat >>/etc/nginx/fastcgi_params <<'EOF'
fastcgi_pass unix:/var/run/php-fpm.sock;
fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
EOF
cat >/etc/nginx/nginx.conf <<'EOF'
include /etc/nginx/modules-enabled/*.conf;
user root;
events {}
http {
  include mime.types;
  map $http_upgrade $connection_upgrade { default upgrade; '' close; }
  limit_req_zone $binary_remote_addr zone=authlimit:1m rate=30r/m;
  root /usr/local/emhttp;
  server {
    listen 80;
    auth_request /auth-request.php;
    include /etc/nginx/conf.d/locations.conf;
  }
  server {
    listen unix:/var/run/nginx.socket;
    location ~ /pub/(.*)$ {
      nchan_publisher;
      nchan_channel_id "$1";
      nchan_message_buffer_length $arg_buffer_length;
      nchan_message_timeout 0;
    }
  }
}
EOF
nginx

# A session as the login page would have made it.
mkdir -p /tmp/sessions
printf "unraid_login|i:%s;" "$(date +%s)" >/tmp/sessions/sess_testsession0123456789abcdef
echo "unraid_$(printf localhost | md5sum | cut -d' ' -f1)=testsession0123456789abcdef" >/test/cookie
