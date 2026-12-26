# 商家电脑接入 ZRWEB v1

本文仅说明收件。交付使用[独立交付接口和凭据](DELIVERY_API.md)，收件确认不会触发交付。

交给接入端的说明：将新来源设为 zrweb。只从商家电脑主动拉取 HTTPS，建议每 1 至 3 分钟一次，避免任务重叠。凭据使用同步专用文件，禁止写进源码、日志或 URL。每页先将完整清单和原文写入持久队列，同事务推进游标。另从头分页补查未确认记录。按来源、店铺、提交 ID 去重，逐件下载并核对字节数和摘要，全部持久化后才确认。一个失败不阻塞其余记录。确认只表示电脑已收齐。

## 独立测试下载器

Python 3.10+，不需要 pip。用空白专用目录和测试凭据执行。会真实发送确认，勿直接对生产数据试跑。

```powershell
python client/sync.py https://inbox.example.com D:\ZRTest --key-file D:\Private\sync.secret --pc demo-pc
```

一次运行后退出。目录内 queue.db 持久保存游标和队列。按店铺、提交 ID 存放原文、manifest.json 和带 file_id 的文件，原名映射在清单内。下载未完保留 .part，下次续传。已有文件内容冲突时报错，需人工处理。退出码 0 表示本轮完成。该示例不写入现有订单系统，不执行制作、派单、收费或发货。

## 接口

公开 GET /health。下述路径前缀 /api/v1，全部要求请求头 `Authorization: Bearer <同步密钥>`，有效范围为两店读取及同步状态、确认。无定时失效，服务端轮换并重启后旧凭据失效。POST 使用 JSON。

- GET /submissions?cursor=0&limit=100 从头按服务器递增序号拉取，limit 为 1–100。下一页传 next_cursor，has_more 为 false 时保存游标等待后续增量。不要用时间戳代替游标。
- GET /submissions?acknowledged=false 从 0 开始独立分页，管理员重新同步也从这里补拉。支持 shop_id、order_key、order_no（原号去首尾空格）、from（含）、to（不含），时间用 RFC3339 精确到秒，URL 中加号编码为 %2B。过滤查询不要覆盖全局游标。
- GET /submissions/{submission_id} 获取单次记录。state 为 received / downloading / failed / verified，清理预留 cleaned。review 独立表示是否待人工核对，flags 保留原始异常。时间按北京时间输出。
- GET /files/{file_id}/content 下载原件，支持 Range: bytes=已收字节数-。206 时核对 Content-Range，200 时从头写入临时文件，416 时检查本地长度。核对大小及 SHA-256。
- POST /submissions/{submission_id}/status 传 `{"state":"downloading"}` 或 `{"state":"failed","reason":"校验失败"}`。原因不要带凭据或本机路径。
- POST /submissions/{submission_id}/ack 确认。提交号与路径一致，电脑名、带时区时间、完整清单必填。纯文字也须保存原文，传空数组。缺件、多件、重复 ID 或摘要不符返回 409，合法重复确认返回首次确认。

示意响应（ID 缩短，样例文件为三个字节 abc）

```json
{"items":[{"source":"zrweb","submission_id":"sub_demo","shop_id":"branch02","order_no":"000123","order_key":"分店02-000123","batch":"02","batch_raw":"2","submitted_at":"2026-12-27T10:30:00+08:00","project_name":null,"deadline":null,"requirements":"请替换上次的说明。","flags":[],"review":false,"state":"received","reason":"","updated_at":"2026-12-27T10:30:00+08:00","ack":null,"file_count":1,"files":[{"file_id":"file_demo","original_name":"说明.txt","size_bytes":3,"sha256":"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad","state":"available"}],"cursor":"42"}],"next_cursor":"42","has_more":false}
```

对应的确认请求体

```json
{"submission_id":"sub_demo","computer_id":"office-pc","verified_at":"2026-12-27T10:32:00+08:00","files":[{"file_id":"file_demo","size_bytes":3,"sha256":"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}]}
```

一般错误格式为 `{"error":{"code":401,"message":"同步凭据无效"}}`。400 参数错误，401 需检查凭据，403 来源错误，404 入口或文件不存在，409 冲突，410 临时件过期或附件已清理，413 超限，421 域名不符，429 按 Retry-After 退避，500 稍后重试，507 存储不足。代理错误及非法 Range 可能为纯文本。文件状态 missing 需人工排查，cleaned 预留给已清理记录。

## 正式归档边界

根目录由商家电脑选择。order_no 永远按字符串处理。用 order_key 分目录，主店为规范化单号，分店自动加“分店02-”。保留客户要求.txt、分批要求/批次-时间-提交ID.txt、原始资料/第01批/ 等结构。文件名必须在本地再次校验，遇同名用 file_id 区分。保留旧件和内部备注。遇网盘同号、疑似不同客户或要求冲突提示人工复核，网站不读取网盘，无法比对其他来源。
