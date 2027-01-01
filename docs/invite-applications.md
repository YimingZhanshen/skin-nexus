# 校外邀请码申请 API v1

Skin 站内通知与审核页已接入，官网前端另行接入。全流程无需 SMTP、验邮或指定审核员。所有时间均为 UTC Unix 秒。申请等候 7 天，通过或拒绝后从决定时重新计 48 小时。注册核销即停止展示。过期优先于已用，届时删除未核销码及联系资料，已用码保留注册记录。每分钟分批回收，读取及注册另做即时截止检查。

## 官网浏览器与 PHP

浏览器用 crypto.getRandomValues 独立生成 32 字节 token 与 16 字节 Idempotency-Key，均转小写 hex。receiptHash = SHA256(token 的 64 字符 ASCII 文本) 小写 hex。**浏览器先持有凭证再提交**，只向 PHP 提交摘要和申请资料，网络超时必须保留同一组值重试。页面离开前提供复制或保存私链的提示，丢失无法通过邮箱找回。成功后浏览器本地拼接官网 /invite-result#token，# 后为实际 token。页面读取 fragment 后立即 history.replaceState 清除片段，使用内存保存，禁第三方脚本、统计、缓存和 Referer。不得以 query、路径或日志传递 token。只有查询时把 token 放在 HTTPS JSON 请求体中。

PHP 对外仅同源 POST，校验 Origin、JSON 大小及字段，按真实 IP、邮箱假名和全站限流，建议每 IP 5 次/10 分钟，必要时加人机验证。不要转发 Cookie 或管理凭证。固定内网目标、禁止重定向，跨机使用 TLS，公网反代拒绝 /internal/。禁记录请求体、签名和响应体，错误与成功均 no-store。PHP 转发查询时仅由可信代理重建客户端 IP，配置 SKIN_TRUSTED_PROXIES，禁止客户端自报地址。

## 内部提交

POST /internal/v1/invite-applications，Content-Type application/json，最多 4096 字节。配置 SKIN_INVITE_KEY_ID（1–32 位小写字母数字或短横线，稳定来源）与 SKIN_INVITE_SECRET（独立随机 32 字节的小写 hex，解码后作密钥），缺失或不合规返回 503。必须用固定路径，无查询串。请求示意（尖括号替换为实际值）

    {"displayName":"访客","email":"guest@example.test","reason":"申请参与建造","receiptHash":"<64 hex>"}

称呼 1–40 字、说明 1–500 字，邮箱可省略，最多 254 字节，仅作为未验证备忘。请求头 X-Invite-Key、X-Invite-Time（秒，允许前后 300 秒）、X-Invite-Nonce（随机 16 字节小写 hex）、Idempotency-Key、X-Invite-Signature。签名为以下七项用 LF 拼接，无末尾换行，PHP 使用 hash_hmac('sha256', $canonical, hex2bin($secret))。

    Key ID
    时间戳
    nonce
    POST
    /internal/v1/invite-applications
    Idempotency-Key
    hash('sha256', $rawBody)

上列共七行，按原始请求字节签名。每次请求换 nonce，跨实例数据库去重。重试保持原始 body 和幂等键不变，仅对超时、429、503 退避重试。成功及相同重试均 200 {"ref":"<16 hex>"}，不返回 token。摘要和来源幂等键分别唯一，冲突 409。没有管理员时 503，不落申请。每个 permission>0 的账户同事务收到 kind=invite.application、tid=0、ref=公开编号。通知按现有 /me 和收件箱拉取，前端按 kind 构造本站管理页链接，已读不代表已审，补中英文词条。

PHP 签名示例（变量来自服务配置或本次请求，勿记录日志）

```php
$ts = (string) time();
$nonce = bin2hex(random_bytes(16));
$path = '/internal/v1/invite-applications';
$canonical = implode("\n", [$keyId, $ts, $nonce, 'POST', $path, $idempotencyKey, hash('sha256', $rawBody)]);
$signature = hash_hmac('sha256', $canonical, hex2bin($secret));
$headers = [
    'Content-Type: application/json',
    'X-Invite-Key: ' . $keyId,
    'X-Invite-Time: ' . $ts,
    'X-Invite-Nonce: ' . $nonce,
    'Idempotency-Key: ' . $idempotencyKey,
    'X-Invite-Signature: ' . $signature,
];
```

验收时保留同一份原始 JSON 字节，避免序列化顺序或空白变化。密钥轮换保持来源 ID 不变。站点通知只含随机短号，前端使用 `/admin/invite-applications?ref=<ref>`，验证 16 位小写 hex 后再构造链接。未登录时先登录，再回到同一条申请。标记通知已读不代表已审批。

## 管理端

使用 Skin 登录会话，沿用账号验证门禁，纯机器令牌无权访问。写入带同源 Origin 和 application/json。所有有效管理员均可操作。

- GET /api/admin/v1/invite-applications?status=pending&page=1&perPage=20，status 可省略或为 pending、approved、rejected、expired，perPage 最大 100。200 返回 {items,total,page,perPage}。
- GET /api/admin/v1/invite-applications/{ref} 返回单条。列表和详情字段 ref、displayName、email（脱敏）、reason、status、publicReason、createdAt、reviewedAt、reviewedBy、expiresAt、used。未审时间和 UID 为 0，过期隐藏个人资料。申请文字与公开说明按纯文本展示。
- POST /api/admin/v1/invite-applications/{ref}/decision 传 {"decision":"approved"} 或 {"decision":"rejected","publicReason":"请补充说明"}，拒绝说明 1–300 字，禁止填写隐私。200 返回最新详情，409 刷新详情，禁止自动重复审批。原有邀请码管理权限仍可见码。

审核结果写入审计日志，与审核同一事务：通过记 `invite_application_approve`，拒绝记 `invite_application_reject`，明细为 `{"application":"<ref>","reason":"<拒绝理由>"}`（通过时没有 reason）。称呼、邮箱、申请说明与邀请码不进审计。拒绝理由不随申请到期清理，所以同样禁止填写隐私。

## 私链查询

POST /api/v1/invite-applications/receipt 传 {"token":"<64 hex>"}，每进程每分钟每 IP 60 次、每摘要前缀 12 次。200 返回 {status,expiresAt}，pending 等待，approved 另含 invite_code 和 registerUrl，rejected 另含 publicReason，used 已核销，expired 已回收。剩余时间按 expiresAt 计算，建议手动刷新。响应 Cache-Control: private, no-store。禁止在日志、埋点或错误报告记录码或凭证。

站点开启维护模式时，提交与查询均返回 503，按上面的规则退避重试，已提交的申请照常计时。

错误按 HTTP 状态处理，400 请求无效，401 签名错误，403 权限或来源不符，404 未找到，409 nonce 重放或冲突，429 限流，503 未配置或暂不可用。原管理认证错误沿用现有 envelope。

应用错误返回 `{error,code,message}`，error 与 code 相同。400 对应 common.bad_body，401 对应 common.unauthorized，机器入口 403 对应 common.forbidden，404 对应 invite.code_not_found，409 对应 common.conflict，429 对应 common.rate_limited，503 对应 common.unavailable。审批不存在、已决或过期的申请均返回 409。私链失效返回 200 expired，未知摘要返回 404。管理端状态 approved 且 used=true 对应私链 used。注册链接来自 Skin 站点公开地址的 /register，官网应校验目标源。上线前确认注册开放、要求邀请码且前端已支持新通知类型。

## 数据兼容

旧 invitation_codes 见 server/migrations/mysql/0006_invitation_codes.sql 与 internal/migrate/import.go 的保留主键导入。名单 description、旧码和核销语义不变。新业务元数据与 nonce 独立存放，迁入旧站初始无申请，不从旧备注推断申请。备份恢复须一起保留申请与码的关联，禁止只恢复邀请码。关闭签名配置只停新申请，仍须运行查询、审批与回收。
