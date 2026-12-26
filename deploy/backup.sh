#!/usr/bin/env bash
# Cold snapshot: schedule outside business hours. Keep secrets private.
set -euo pipefail
umask 077
dir=/var/lib/zrweb
destination=${1:?Provide an absolute private backup directory outside the data and web directories}
[[ $EUID == 0 && $destination == /* && -f $dir/inbox.db ]]
mkdir -p -- "$destination"
destination=$(realpath "$destination")
case "$destination/" in /var/lib/zrweb/*|/www/wwwroot/*) exit 1;; esac
file="$destination/zrweb-$(date +%Y%m%d-%H%M%S).tar"
[[ ! -e $file && ! -e $file.part ]]
systemctl is-active --quiet zrweb
trap 'systemctl start zrweb' EXIT
systemctl stop zrweb
tar -C /var/lib -cf "$file.part" zrweb
systemctl start zrweb
trap - EXIT
tar -tf "$file.part" >/dev/null
mv "$file.part" "$file"
sha256sum "$file" > "$file.sha256"
echo "$file"
