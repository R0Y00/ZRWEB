# 备用方案 · 终端和 systemd 独立托管

此方案和宝塔的「Go项目」二选一。以下目录和命令只适用于 systemd 安装。

# ZRWEB · 双店资料收件

面向微信和手机浏览器的订单资料提交页。两个店铺入口，商家共用一个管理页。支持纯文字、分片续传、补交、独立回执、私有附件、同步校验和手工下载。页面、脚本、图标和二维码生成均随程序提供，不访问外部 CDN。

**部署环境**　Linux x86_64、systemd、宝塔 Nginx。仓库含约 9.8 MiB 的静态可执行文件。无需服务器编译，无需 Docker、Node、外部数据库或运行 Python。ARM 需要另行构建。

## 首次安装

请在宝塔终端以 root 执行。先为服务器配置此私有仓库的只读 Deploy Key，确认能用 SSH 访问 GitHub。使用专用域名，将下方示例域名换成自己的域名。仓库和私有数据都放在网站根目录以外。

```bash
git clone --depth 1 git@github.com:R0Y00/ZRWEB.git /opt/zrweb
cd /opt/zrweb
bash deploy/install.sh https://inbox.example.com
```

安装脚本创建低权限用户 zrweb、/var/lib/zrweb 私有目录、/usr/local/bin/zrweb 和同名 systemd 服务，启用开机自启并检测本机健康状态。它不会配置宝塔、证书或 DNS。安装需要 git、curl、runuser、useradd、sha256sum 和可用的 8787 端口。

1. 在宝塔为域名建立独立的纯静态站点，配置有效证书和强制 HTTPS。上线前自行确认备案及服务商要求。保留面板证书验证规则。
2. 将 [deploy/nginx.conf](../deploy/nginx.conf) 的 location 放入该站点 HTTPS 的 server 块。已有相同位置的反代请替换，避免同时启用静态缓存、PHP 和重写。检查配置后重载。无需公网开放 8787。代理须保留原域名并覆盖 X-Real-IP。若启用 CDN 或前置代理，另行配置可信来源和禁用缓存。
3. 打开 `https://你的域名/health` 应看到 `{"ok":true}`。根路径返回 404 属正常现象。打开 `https://你的域名/admin`，使用服务器私有文件 `/var/lib/zrweb/admin.secret` 内的随机密码。会话有效期 12 小时，服务重启需重新登录。
4. 点击各店的“链接与二维码”，分别复制、下载和试扫。入口可单独暂停或更换。更换后旧链接永久失效，正在上传的用户也受影响。勿把后台或同步凭据发给客户。
5. 商家电脑仅需 `/var/lib/zrweb/sync.secret`，请经安全渠道传输，文件仅本人可读。先在独立测试实例联调，再发正式入口。[接口及下载示例](API.md) · [测试记录](TEST.md)

## 日常管理

```bash
cd /opt/zrweb
systemctl status zrweb
journalctl -u zrweb -n 50
# 低峰期冷备，确认目标空间充足并另存到受控的独立介质
bash deploy/backup.sh /var/backups/zrweb
# 从受信任的 main 更新，检查改动后安装
git pull --ff-only
bash deploy/install.sh
```

只执行 git pull 不会替换正在运行的程序。宝塔计划任务可定时执行备份命令。备份期间短暂停止收件，脚本打包整个私有目录并生成校验文件，包含客户资料、数据库、配置和密钥，需要限制访问并自行安排保留与异地备份。当前没有自动删除已提交附件的任务。

**回滚**　升级更换程序时旧版存为 /usr/local/bin/zrweb.previous。数据库格式兼容时，停服务后用 `install -m 0755 /usr/local/bin/zrweb.previous /usr/local/bin/zrweb`，再启动服务。若有数据库变更，先核对版本并恢复配套快照。保留升级后的新增订单以便人工合并。

**恢复演练**　用 `sha256sum -c /备份位置/备份名.tar.sha256` 核验自己生成的归档，解到空的私有目录。确认 zrweb 子目录中有 inbox.db、objects、两个 secret 和配置。生产恢复须先停服务并另存完整现状，将恢复的 zrweb 目录放回 /var/lib/，属主和组设为 zrweb，目录权限 0700。启动后核对链接、订单数和文件 SHA-256。恢复旧备份会恢复旧凭据和链接，按需及时轮换。

**凭据轮换**　以 root 执行下面其中一条，再重启服务。同步密钥变化后电脑端也要更新。

```bash
runuser -u zrweb -- env ZR_DATA=/var/lib/zrweb /usr/local/bin/zrweb rotate-admin
runuser -u zrweb -- env ZR_DATA=/var/lib/zrweb /usr/local/bin/zrweb rotate-sync
systemctl restart zrweb
```

## 容量、成本与隐私

编辑 `/var/lib/zrweb/config.json` 后重启生效，见[配置示例](../deploy/config.example.json)。Origin 须与公开地址完全一致，不带尾斜杠。变更监听端口时同步修改反代。

|项目|默认设置|
|---|---|
|单文件 / 单次 / 数量|100 MiB / 300 MiB / 15 个|
|上传|每片 2 MiB，每页串行，上传分片和下载共用 3 个并发名额|
|附件配额|10 GiB，含未提交文件的预留大小，达到 80% 提醒|
|磁盘保护|保留 1 GiB，剩余少于保留量加一单上限时提醒|
|临时文件|最后活动后 24 小时起清理，启动时和每小时检查|
|每 IP 每分钟|全部请求 600 次，登录 8 次，新文件 40 个，提交 15 次|
|进程|Go 软内存目标 96 MiB，GOMAXPROCS=2，实际内存随并发变化|

按每天 20 单、平均 10 MiB 估算，30 天约上传 5.86 GiB，电脑下载一次产生约 5.86 GiB 出站，另算重试、手工下载和异地备份。默认配额约 51 天用完。软件无需付费服务，实际带宽、存储、域名和备份费用按云商套餐计算。请在云服务商面板监测总流量，在管理页关注磁盘和待同步记录。

资料仅用于处理本单。客户无需实名。服务器、数据库或备份管理员都可能读取原件及文字，需事先约定授权、保留期与删除流程，并在配置中调整联系提示。附件以随机名存放，按扩展名、大小检查，未做内容鉴毒，下载后需按不可信文件处理。不要公开数据目录、访问日志或备份。请限制宝塔及 SSH 权限。默认两店由同一管理员和一个同步端共同管理。

## 本机开发

Go 1.25.6，依赖锁定见 go.mod、go.sum 和 THIRD_PARTY.txt。Windows 运行 `./build.ps1` 生成 Linux 发布文件和 dist/zrweb-preview.exe。变更 Go 或 web 内容后，重新构建并一起提交 deploy 下的二进制和 SHA256SUMS。

```powershell
$env:ZR_DATA='preview'
.\dist\zrweb-preview.exe init http://127.0.0.1:8787
.\dist\zrweb-preview.exe links
.\dist\zrweb-preview.exe serve
```

init 只需一次。测试数据留在 preview，勿上传到正式服务器。
