#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
[[ $EUID == 0 ]] || { echo 'Run as root.' >&2; exit 1; }
[[ $(uname -sm) == "Linux x86_64" ]] || { echo 'This build requires Linux x86_64.' >&2; exit 1; }
for tool in systemctl runuser curl sha256sum; do command -v "$tool" >/dev/null; done
sha256sum -c SHA256SUMS
dir=/var/lib/zrweb
bin=/usr/local/bin/zrweb
service=/etc/systemd/system/zrweb.service
if [[ ! -f $dir/config.json ]]; then
  [[ $# == 1 && $1 =~ ^https://[A-Za-z0-9.-]+$ ]] || { echo 'Usage: bash deploy/install.sh https://inbox.example.com'; exit 1; }
  [[ ! -e $bin && ! -e $service && ! -e $dir ]] || { echo 'Existing installation detected. Inspect it first.'; exit 1; }
  if ! id -u zrweb >/dev/null 2>&1; then
    useradd --system --user-group --home-dir "$dir" --no-create-home --shell /sbin/nologin zrweb
  fi
  install -d -m 0700 -o zrweb -g zrweb "$dir"
  install -m 0755 zrweb-linux-amd64 "$bin"
  runuser -u zrweb -- env ZR_DATA="$dir" "$bin" init "$1"
else
  [[ $# == 0 ]] || { echo "Already initialized. Omit domain when upgrading."; exit 1; }
  [[ -f $dir/admin.secret && -f $dir/sync.secret && -f $bin ]] || exit 1
  if ! cmp -s "$bin" zrweb-linux-amd64; then
    install -m 0755 "$bin" "$bin.previous"
    install -m 0755 zrweb-linux-amd64 "$bin.next"
    mv -f "$bin.next" "$bin"
  fi
fi
install -m 0644 zrweb.service "$service"
systemctl daemon-reload
systemctl enable zrweb
systemctl restart zrweb
for i in {1..15}; do
  if systemctl is-active --quiet zrweb && runuser -u zrweb -- env ZR_DATA="$dir" "$bin" links > /dev/null 2>&1; then
    domain=$(sed -n 's/.*"Origin": *"https:\/\/\([^"]*\)".*/\1/p' "$dir/config.json")
    addr=$(sed -n 's/.*"Listen": *"\([^"]*\)".*/\1/p' "$dir/config.json")
    if curl -fsS --max-time 2 --noproxy '*' -H "Host: $domain" "http://$addr/health" 2>/dev/null | grep -q '"ok":true'; then
      echo "Ready. Configure HTTPS reverse proxy, then open https://$domain/admin"
      echo "Private credentials in $dir/{admin,sync}.secret"
      exit 0
    fi
  fi
  sleep 1
done
echo "Health check failed. Inspect journalctl -u zrweb -n 50" >&2
exit 1
