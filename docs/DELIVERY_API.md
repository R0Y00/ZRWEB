# 交付 API v1 · Windows 端接入约定

收件继续使用 [API.md](API.md)。交付使用独立凭据。所有路径相对商家配置的 HTTPS 站点，不带本机路径。交付中心关闭时相关路由返回 404。只有隔离联调确认后才启用生产。

## 权限与通用规则

凭据由首次开启交付的实例自行生成。交付数据目录下 keys 中的文件名为 `{shop_id}-{kind}-{role}.secret`，如 `branch02-final-upload.secret`。两个店铺 main、branch02，两个类型 final、preview，分别发放。每次只传对应文件的一行内容作为 Bearer 凭据。禁止记录请求头、提取码、原始响应、二维码、链接或客户资料。禁止携带凭据跟随跳转。

|身份|可用接口|
|---|---|
|upload|该店该类型正式单的读取、建档、上传、校验|
|publish|同范围读取、发布、取码、取链接、报告复制或人工操作|
|test|仅同店同类型虚构测试单，上述两组权限，永远不能操作正式单|
|admin.secret 登录会话|网页管理、取码、撤销、换码、换链接、延期、回退和人工操作。无机器发布权限|
|sync.secret|仅原收件接口，不能用于交付|
|客户|仅取件页面，提取码通过后的一小时授权只对应当前链接和版本|

- 机器路径前缀 `/api/v1`。GET、POST、PUT 均传 `Authorization: Bearer <从安全配置读取>`。所有 POST/PUT 传 `Idempotency-Key`，建议随机 UUID。JSON 用 UTF-8，二进制分片用 application/octet-stream。时间为北京时间 ISO 8601，字节数、revision、金额为整数，标识、订单号、版本号和游标均用字符串。
- 写入前先将幂等键、动作、目标、请求体和预期版本持久化。相同权限、相同键、相同站点、路径及**完全相同字节**重放成功响应，内容或分片头不同返回 409。发布响应丢失时原样重复该 POST 即可取回结果。幂等响应是当时的快照，随后 GET 最新状态，核对 revision、version_id 和 active，再使用新键调用 info。不要将旧话术重新发给客户。
- 订单 ID 规则沿用收件。分包名限 1–48 个 ASCII 字母、数字、下划线或短横线，缺省 bundle。身份由店铺、规范化单号、分包、类型和 test 共同确定。不得把测试单改为正式单。
- 正式联动只接受电脑面板经操作者确认的包。核准 ID 必须绑定本次交付、实际文件摘要和清单，一次一号。服务端核对授权、声明、字节和状态，无法独立查证收款、验收或水印真实性。请在电脑端发布前再次比对文件、状态及复核版本。不要向未经核准的进程提供发布凭据。

## 一次完整调用

下文标识、摘要和域名为占位示意，真实调用从响应与本机文件取得。可运行的完整上传示例见 [delivery_demo.py](../client/delivery_demo.py)。以下示例用 branch02-final-test 凭据。正式单设 test 为 false，分开使用上传和发布凭据。

**1. POST /api/v1/deliveries** 创建或取回。正式订单没有本站收件记录时，须在商家确认历史来源后额外传 `"historical_confirmed":true`。不会写入收件库。

```json
{"shop_id":"branch02","order_no":"000123","order_key":"分店02-000123","kind":"final","package_key":"bundle","test":true}
```

响应示意，后续引用 delivery_id。

```json
{"delivery_id":"del_example","shop_id":"branch02","order_no":"000123","order_key":"分店02-000123","kind":"final","package_key":"bundle","test":true,"revision":0,"version_id":"","state":"draft","requests":0,"downloads":0}
```

**2. POST /api/v1/deliveries/del_example/uploads** 登记单个文件。定稿仅 ZIP，仅读目录结构，不解压。预览仅水印 JPG、JPEG、PNG、WebP、PDF，检查文件头。文件名和商家版本号会展示给客户，请勿包含内部信息。相同版本号和相同内容复用，换内容必须换版本号。

```json
{"version":"V1","filename":"交付资料.zip","size_bytes":2300000,"sha256":"<整个文件的小写64位十六进制摘要>"}
```

```json
{"upload_id":"ver_example","version_id":"ver_example","state":"uploading","chunk_size":2097152,"offset":0,"upload_expires_at":"2026-12-28T10:00:00+08:00","size_bytes":2300000}
```

**3. GET /api/v1/uploads/ver_example** 获取上面的最新进度。offset 为已持久化的连续字节数，等于总长时直接 complete。每次继续前确保文件摘要未变。顺序 PUT，从第 0 片开始，每片 2097152 字节，最后一片为剩余字节。分片摘要单独计算。

```http
PUT /api/v1/uploads/ver_example/parts/0
Authorization: Bearer <上传凭据>
Idempotency-Key: <本片UUID>
Content-Type: application/octet-stream
Content-Range: bytes 0-2097151/2300000
X-Part-SHA256: <第一片摘要>

<原始二进制>
```

第二片路径以 /1 结尾，范围 `bytes 2097152-2299999/2300000`。返回更新后的上传对象。重复片内容一致时允许重发，乱序或内容变化返回 409。进度不确定先 GET。最后一次成功写入后 24 小时到期，每小时回收未完成文件。已过期请使用新的商家版本号重新登记。

**4. POST /api/v1/uploads/ver_example/complete** 请求体 `{}`。同步完成校验，调用期间为校验中，无需轮询异步任务。只在大小、整包摘要、类型都通过后封存。校验失败不发布，摘要错误应重新生成清单并换新版本号。

```json
{"version_id":"ver_example","state":"ready","size_bytes":2300000,"sha256":"<实际摘要>","offset":2300000,"ready_at":"2026-12-27T10:02:00+08:00"}
```

**5. POST /api/v1/deliveries/del_example/publish** 使用发布权限。revision 用商家确认清单时的快照值。不得在冲突后自动改为最新数值。单位为分，定稿必须总价为正、实收不少于总价。仅通过收件确认或待验收不满足发布条件。

```json
{"revision":0,"version_id":"ver_example","sha256":"<实际摘要>","approval_id":"<本机核准记录ID>","not_cancelled":true,"manifest_confirmed":true,"unchanged":true,"reviewed":true,"accepted":true,"total_fen":10000,"paid_fen":10000}
```

预览创建时使用 preview 类型及对应权限，发布时使用以下字段，不能借此发布 ZIP。

```json
{"revision":0,"version_id":"ver_preview","sha256":"<实际摘要>","approval_id":"<预览核准ID>","not_cancelled":true,"manifest_confirmed":true,"unchanged":true,"watermarked":true}
```

正式响应摘录

```json
{"shop_id":"branch02","order_key":"分店02-000123","delivery_id":"del_example","version_id":"ver_example","revision":1,"state":"active","url":"https://example.invalid/d/<随机标识>","expires_at":"2027-01-03T10:03:00+08:00","info_path":"/api/v1/deliveries/del_example/info"}
```

**6. POST /api/v1/deliveries/del_example/info** 传 `{"revision":1}`，返回当前交付字段及 url、code、expires_at。仅 active 时可重取并写审计。不需要码可用 /link。电脑版自行生成可编辑话术，写系统剪贴板成功后 POST 同路径下的 /copied。只有商家明确操作才能调用 /sent 或 /received，三者均传当前 revision，仅记事件，不改变业务状态。建议模板如下。

> 你的资料整理好啦，打开下面的链接就能下载。
> {取件链接}
> 提取码 {提取码}
> 有效期到 {北京时间}，记得及时保存哦。

## 查询、更新和取件

- GET /api/v1/deliveries/{delivery_id} 返回状态、versions 和最近 100 条 events。用 `?before=上页最小seq` 继续查旧事件。事件带 seq、at、actor、version_id、action、bytes。上传 ID 与版本 ID 在 v1 共用，身份只在所属交付内有效。当前版本以顶层 version_id 为准，历史版本仍保留 published 和首发时间。
- GET /api/v1/deliveries?cursor=0 按交付最新事件序号返回变化的当前快照，每页最多 100 条。保存 items 后推进 next_cursor，has_more 表示继续。可选 shop_id、order_no、order_key、version、date（当前发布时间日期）、state、test、downloaded（当前版本有下载请求）。每组权限独立维护无过滤游标。过期按时间计算，无新事件时也需按 expires_at 判断或单独刷新。
- v1 中续期、撤销、换码、换链接和回退只开放给网页管理员。换版重复步骤 2–6，不换链接和提取码。正常首次发布有效 7 天。换版、回退不延长有效期、不解除撤销。撤销后须明确换链接才可解除，过期仍须延期。状态为 draft、active、expired、revoked。每次变更都会使旧下载授权失效。
- 公开入口 /d/{token} 仅提供提取码表单。下载只接受当前版本和该链接的授权 Cookie。单段 Range 支持 If-Range 和版本 ETag，旧版本路径失效。完整 200 且服务端写完全部字节才记 complete，206 仅记 range，连接中断记 interrupted，服务崩溃时可能只留下 start。无法证明客户实际保存、打开或确认收货。已开始的传输和已经取得的副本无法收回。

## 错误处理

请求带响应头 X-Request-ID。常规错误形如 `{"request_id":"req_example","error":{"code":409,"message":"版本已变化，请刷新后重新确认"}}`。Nginx 错误和非法下载范围可能为纯文本。

|HTTP|处理|
|---|---|
|400 / 401 / 403|字段或范围无效 / 凭据无效 / 越权或核准条件不足，纠正后重试|
|404 / 410|记录不存在、功能未启用或链接已换 / 已过期或撤销|
|409|缺片先查 offset，内容或版本冲突先核对，禁止盲发|
|413 / 415 / 416|超限 / 文件格式错误 / 断点无效|
|422|关联、摘要或版本归属不符，停止并人工检查|
|429|限频、并发或当日下载预算不足，按提示退避|
|500 / 507|服务写入失败或空间不足，保留原包与幂等键，排除原因后恢复|
