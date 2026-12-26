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
  [[ ! -e $bin && ! -e $service && ! -e $dir ]] || { echo 'Existing installation detected. Inspect it first.'; exit 1; }
  if ! id -u zrweb >/dev/null 2>&1; then
    useradd --system --user-group --home-dir "$dir" --no-create-home --shell /sbin/nologin zrweb
  fi
  install -d -m 0700 -o zrweb -g zrweb "$dir"
  install -m 0755 zrweb-linux-amd64 "$bin"
  runuser -u zrweb -- env ZR_DATA="$dir" "$bin" init
else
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
    addr=$(sed -n 's/.*"Listen": *"\([^"]*\)".*/\1/p' "$dir/config.json")
    if curl -fsS --max-time 2 --noproxy '*' "http://$addr/health" 2>/dev/null | grep -q '"ok":true'; then
      echo "Ready. Configure HTTPS in the panel, then open /admin on the bound domain."
      echo "Private credentials in $dir/{admin,sync}.secret"
      exit 0
    fi
  fi
  sleep 1
done
echo "Health check failed. Inspect journalctl -u zrweb -n 50" >&2
exit 1
