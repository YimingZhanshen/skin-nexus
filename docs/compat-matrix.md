---
description: "SkinNexus 与 blessing / yggdrasil-connect 的兼容矩阵：Yggdrasil 硬契约、OIDC 免密、联盟兼容面、可选服务器接入与刻意偏差台账。"
---

# 兼容矩阵 —— blessing / yggdrasil-connect 契约对照

> 依据：2026-10-23 对线上 legacy 站点全量只读实测（报文留档于维护者本地，不随仓库分发）
> 与上游源码级审计。图例：✅ 达成 / 🔧 实测后修复 / ⚠️ 缺口 / ➖ 不复刻。
> 2026-12-31 增量：authlib-injector PR #303 新增可选 `serverRoutes` 发现——我方不下发该字段，
> 新客户端回退旧路径（见 §1 表注末条），老客户端不受影响；yggdrasil-connect `e3a672a` 入站验签
> 改 SigV2（`X-Message-Signature-V2` + `X-Union-Audience`）——我方仍是 V1，若 hub 切 V2 会 403（见 §3.2 末段）。

**本表怎么读**：四节从硬到软——[§1](#_1-yggdrasil-面-authlib-injector-硬契约) 是 authlib-injector
硬契约，坏 = 皮肤站不可用；[§2](#_2-yggc-oidc-免密面-sjmcl-等社区启动器契约) 是社区启动器免密契约；
[§3](#_3-兼容面) 是联盟与旧客户端兼容面；[§4](#_4-取舍与偏差-blessing-1-1-口径) 是与老站的
**刻意差异与已知偏差**台账。表内只放结论，格子写「深说见下」的完整考据（含事故复盘）都在各表
下方的折叠块里，**可以先不读**。

## 1. Yggdrasil 面（authlib-injector 硬契约）

| 端点 | legacy 实测行为 | SkinNexus | 状态 |
|---|---|---|---|
| `GET /api/yggdrasil` 与 `/api/yggdrasil/` | meta + `feature.non_email_login` + `feature.openid_configuration_url` + skinDomains + PEM 公钥 | 同形；skinDomains 按旧站公式（深说见下） | 🔧 |
| `authserver/authenticate` | 单角色自动绑定 `selectedProfile`；token 为 JWT | 同形 | 🔧 |
| `authserver/validate` / `invalidate` / `signout` | 恒 204 | 同 | ✅ |
| `authserver/refresh` | 旧 token 立废；支持 `selectedProfile` 选角 | 已绑定角色的令牌不可改绑；未绑定的旧令牌首次刷新可选定角色 | 🔧 |
| `sessionserver/join` | `selectedProfile` 为**裸 UUID 字符串**；强制 token↔角色绑定（403 中文错误体） | 双形态容错（字符串/对象、32hex/连字符）+ 同款错误面；未绑定令牌拒绝进服 | 🔧 |
| `sessionserver/hasJoined` | 未命中恒 204；命中出签名 profile | 同（含 IP 比对 fork 语义） | ✅ |
| `sessionserver/profile/{uuid}` | 签名矩阵 | 同 | ✅ |
| `api/profiles/minecraft`（POST）/ `api/users/profiles/minecraft/{name}` | 200 / 未命中 204 | 同 | ✅ |
| `api/profiles/minecraft/{name}` 别名、`minecraftservices/publickeys` | 旧站 404 | 同样 404（平价） | ➖ |

JWT access token 实测形状：`aud="2"（shared_client_id）、sub=uid、scopes[Select,Server.Join]、selectedProfile=<uuid 字符串>、jti、无 iss`。

<details>
<summary>§1 表注：meta 端点的 skinDomains 公式与「两种拼写各自注册」——可以先不读</summary>

- **skinDomains 公式**：按旧站公式（配置 ∪ Union 成员站 ∪ site_url host ∪ 请求 host，2026-10-23 对齐）。
- **两种拼写各自注册**：不带斜杠才是规范地址（`X-Authlib-Injector-API-Location` 广告的就是它，
  启动器配置框里粘贴的也是它），而 Go 的 ServeMux 对 `{$}` 模式的不带斜杠形式会自己回一个 307——
  那条重定向上没有任何处理器头，跨源读它的浏览器直接按 CORS 失败处理。2026-11-09 补齐 Yggdrasil
  与 Union 的规范地址注册，并增加组装层回归，确保裸地址直接返回 200 且恰好一个 ACAO。
- **`serverRoutes`（2026-12-31 新增表注）**：authlib-injector PR #303（`79a08e6`，2026-12-26）起，新客户端优先读元数据里的可选
  `serverRoutes` 映射；未提供时回退 `<ALI>/authserver`、`/sessionserver`、`/api`、`/minecraftservices`。我方没有返回该字段，
  但 `X-Authlib-Injector-API-Location` 一直由 `server/internal/ygg/http.go:222` 下发，旧前缀全部已挂，回退路径即可命中。

</details>

## 2. yggc / OIDC 免密面（SJMCL 等社区启动器契约）

| 环节 | 契约要点 | 状态 |
|---|---|---|
| 发现 | 启动器读 meta `feature.openid_configuration_url` → discovery 取 `shared_client_id`+端点；两者非空才出「OAuth 登录」按钮 | ✅ |
| discovery | shared_client_id、device/token/jwks 端点、RS256、S256、claims 面 | ✅ |
| device 流 | RFC 8628 纯净流、`/device` 页、`authorization_pending/slow_down`；多角色须选角色、单角色自动绑定、零角色拒绝 | ✅ |
| id_token | RS256 + JWKS keys[0] + aud + `selectedProfile{id,name}`（对象，Select scope 下）+ `availableProfiles` | ✅ |
| userinfo | GET+Bearer、`sub`=uid 字符串、`aud` 数组、scope 分面 claims、401 `Bearer realm="openid"` | ✅ |
| token 贯通 | OAuth JWT 直通 ygg validate/join：须同时带 `Yggdrasil.Server.Join` + `Yggdrasil.PlayerProfiles.Select`；jti 台账；令牌须绑定角色 | ✅ |
| 删角吊销 | 删除角色同事务吊销绑定该角色的 OIDC access/refresh 授权；未绑定令牌无进服权限 | ✅ |
| discovery 挂载 | 根路径 + `/api/yggdrasil/.well-known/...`（启动器截断启发式）双挂载 | 🔧 |

## 3. 兼容面

| 端点 | legacy 实测 | SkinNexus | 状态 |
|---|---|---|---|
| `GET /{player}.json`（CustomSkinAPI R1） | 200 | 同形 | ✅ |
| `GET /usm/{player}.json`、`/skin\|cape/{player}.png` | 旧站 404（插件未装） | 已实现（超集） | ✅ |
| 联盟 hub 的浏览器端成员站取名 | hub 用访客浏览器跨源读成员站元数据回填站名（深说见下） | 规范地址直返 200 + 恰好一个 ACAO，缺一不可（深说见下） | ✅ |
| 成员站列表里的「站名」列（本站页面） | 插件让访客浏览器逐个读成员站回填（深说见下） | 改由本站后台受控出站读取回填，可关（深说见下） | ✅ |
| 联盟安全级别（SL） | 玩家页每次看页跑两跳、不缓存（深说见下） | 同两跳 + 10 分钟缓存 + 三态语义（深说见下） | ✅ |
| 角色改名 / 玩家自删的 hub 通告 | 两个核心事件各发一次 PUT/DELETE，失败只写日志（深说见下） | 同样三条腿由 `account.Service` 通告，失败留审计 + 面板收敛（深说见下） | ✅ |
| 联盟自助诊断（管理面板） | 一跳回探、证据平铺一张表、两态（深说见下） | 同一跳同一形状，按腿分家 + 三态 + JSON 导出（深说见下） | ✅ |
| `enabledFeatures` 能力声明 | hello 按两个 option 追加，启用状态直接写 true/false（深说见下） | 四项按请求读 option，改完即生效不缓存（深说见下） | ✅ |

### 3.1 可选服务器接入边界

这是 SkinNexus 的可选增量面，不是 blessing 1:1 协议；旧 `/api/yggdrasil/**` wire 保持不变。模块默认关闭，关闭时下列端点返回 404。

| 端点 | 权限与行为 | 状态 |
|---|---|---|
| `GET /v/<secret>/sessionserver/session/minecraft/hasJoined` | 按服 URL secret；有效策略拒绝/未命中/故障为空 204，无效/吊销/过期为 404 | ✅ |
| `GET /api/serveraccess/v1/servers/<public_id>/hasJoined` | 可选 Header 模式，`Authorization: Bearer <secret>`；与 URL 模式共用策略链 | ✅ |
| `POST /api/serveraccess/v1/invites/accept` | 已登录且已验证邮箱；显式提交 `{token}`，未验证 403，无效/过期/已使用 404，成功后刷新成员关系与服务器目录 | ✅ |
| `GET /api/serveraccess/v1/players/lookup?q=...` | 仅当前租户 admin/owner；viewer 403，按角色名或 32 位 UUID 精确查询，只返回 `{uid,name,uuid}` | ✅ |
| 服主服务器/邀请/白名单/封禁列表 | `page` 默认 1、`size` 默认 50/最大 200；响应含 `total`、`page`、`size`，服务器列表另含租户总用量 `quotaUsed` | ✅ |
| 平台租户/服务器/审计列表 | `page` 默认 1、`size` 默认 20/最大 200；响应含对应列表键及 `total`、`page`、`size` | ✅ |
| `GET /api/serveraccess/v1/tenants/me/export` | 租户 owner/admin；字段白名单 JSON 附件，超限 413，不含 secret 或全局玩家资料 | ✅ |
| `POST /api/serveraccess/v1/tenants/me/delete-request` | 仅 owner；要求 `confirmation` 精确等于租户名，错误确认 400 且不写状态；事务暂停服务器、吊销凭据并固定宽限期截止时间，重放仍校验并返回原期限 | ✅ |
| `POST /api/admin/v1/serveraccess/tenants/<id>/delete` | 仅网页超管；要求 `confirmation` 精确等于租户名，错误确认（含 `{}`）400 且保留 `sa_*`；未到期 409，到期级联删除 `sa_*`，保留全局身份 | ✅ |
| `attested` 组件身份证明 | 未实现；URL secret 与 Header 都只证明持有凭据，Header 不构成 attested | ➖ |

完整字段、上限、角色与运维约束见 [服务器接入手册](server-access.md)。隔离 SQLite E2E 覆盖邀请、viewer 玩家查询 403、201 行分页/配额、字面搜索、导出隔离、权限矩阵和精确名称删除生命周期；它不替代真实 Minecraft/authlib-injector 客户端或外部数据库验收。

<details>
<summary>§3 表注：legacy 行为与我方实现考据——可以先不读</summary>

**联盟 hub 的浏览器端成员站取名**

- legacy：hub 页面用访客的浏览器跨源读 `bs_root + /api/yggdrasil` 的 `meta.serverName`，
  再读 `/api/union/member` 的 `enabledFeatures` 决定按钮能否用；两条 fetch 共用一个 catch，
  任一条挂掉成员站就显示成「✕ 代号」且禁用。
- SkinNexus：两个端点都要在**不带斜杠**的规范地址上直接返回 200 并带**恰好一个**
  `Access-Control-Allow-Origin`。hub 侧的成员清单里 53 个站都**不存** `name` 字段，
  名称全靠这条跨源读取回填，所以它坏了等于站名在联盟里消失。2026-11-09 修前半
  （`{$}` 的裸 307 不带 CORS）。后半同日实测：反代若整块 `add_header Access-Control-Allow-Origin *`，
  同一个响应就出现两个值，浏览器连 200 一起丢弃（控制台 `multiple values '*, *'` + `net::ERR_FAILED`），
  站名同样是空——`/api/union/member/oauth2/` 那条带凭据的更是重复值与 `*` 双踩。真凶是
  **宝塔网站防火墙的「跨域设置」**（它只在请求带 `Origin` 时注入，`nginx -T` 里搜不到），
  关掉后计数变成 `1/1/1/0`、hub 当场回填站名。修法与验收见 [`deploy.md`](deploy.md) 的「CORS 头」小节。
  hub 上 ECNU 与 nekoplay 至今仍是这个坏法。

**成员站列表里的「站名」列（本站页面）**

- legacy：插件让**访客浏览器**逐个读成员站 `/api/yggdrasil` 取 `meta.serverName` 回填
  （yggdrasil-connect servers.twig:22-33），读到什么显示什么，读不到就空着。
- SkinNexus：本站的 CSP 是 `connect-src 'self'`，那种跨源读在离开浏览器前就被拦死，
  所以改由**本站后台**读：`union.MemberNames` 复用插件/主题市场那套受控出站（只连公网地址、
  拒 IP 字面量、禁重定向、只放 `80/443`、限响应体、每主限速），URL 只取清单里的 scheme + host，
  路径固定为我们自己的 `/api/yggdrasil`。名字后台补（24h 正缓存、30min 负缓存、同一时刻只跑一轮），
  打开页面那一瞬不等待，所以首屏可能只显示地址，下一次就有名字。地址行始终保留。
  不想让服务器外呼的站长可关：面板 `union_resolve_names` 或 `SKIN_UNION_RESOLVE_NAMES=false`，
  关掉后连已读到的名字也不再显示。

**联盟安全级别（SL）**

- legacy：`POST {hub}/code` 用成员钥匙换本站代号，再 `GET {hub}/backend/{code}/security/level`，
  响应体是裸数字；玩家页每次看页都跑两跳、不缓存，失败 `abort(500)` 而前端不查 `response.ok`，
  徽章于是空白（UnionController.php:30-42 + union.twig:177-190）。
- SkinNexus：`GET /api/v1/union/security-level` 走同样两跳，`SL3` 绿、其余黄。差别在：
  结果缓存 10 分钟（失败 1 分钟后重试），上游失败明确报 502 并在页上写「暂时读不到」——
  `SL0` 是一个真实结论（未接入联合黑名单），拿它当兜底会冤枉站长。

**角色名额、改名和退役通告**

- legacy：核心事件 `PlayerProfileUpdated`、`PlayerWillBeDeleted` 各发一次 `PUT /profile/{uuid}`、
  `DELETE /profile/{uuid}`（bootstrap.php:97-119），失败只写日志；插件与核心都没有任何定时对账。
- 玩家自助和插件账号桥通过 `account.Service` 建角、改名及删角。建角在同一事务内锁定用户，按用户上限（未设置时用站点默认值）核对当前数量，再写入角色和映射。
- 自助、插件和管理端改名在角色锁内复核守卫检查过的旧名。名称已改变时返回 409，事务回滚，不发成功通知。并发重映射若先提交，改名响应和 Union 通告均使用重映射后的 UUID，改名本身不重算 UUID。单独删角、自助销号和管理员删号都在提交后按实际删除的映射发送退役通知。
- Union 在单进程内异步尽力投递。已接纳的建角、改名和退役按同一 UUID 的本地提交顺序发送，前一请求结束才发下一请求。销号整批占一个名额，参与所含每个 UUID 的排序。无关 UUID 可以并行。停机先等待生产者退出，再排空队列。
- 队列拒收或请求失败时尝试记录 `union_sync_{create,rename,delete}_failed` 审计，不回滚本地操作。超时、进程退出或多实例写入时不保证远端最终状态。没有持久化重试。面板「同步角色数据」可推送当前名册，退役失败还需核对 hub 上的旧记录。

**联盟自助诊断（管理面板）**

- legacy：管理员点一次 `POST {hub}/diagnose`（10s），hub 把它**回探本站**那一跳的证据原样带回：
  `healthy`、`delay`、`timestamp`、`tls_handshake`（GnuTLS 调试轨迹全文）、`status_code`、`headers`、`body`。
  弹窗把这些**平铺**成一张表，只有成功/失败两态，导出是一份硬编码中文的 HTML（config.twig:115-159）。
- SkinNexus：同一跳、同一形状（wire 未动，`POST /diagnose` + 空 JSON 体 + 成员钥匙头都有测试钉住）。
  差别在三处，都是刻意的：① **按腿分家**——`status` 为 ok 时那四个键描述的是 hub 回探本站，
  为 error 时描述的是 hub 对我们这一跳的答复；平铺读会产出「双向连通正常」下面挂着 `状态码 200`
  与一段响应头这种自相矛盾的表（老插件即如此）。② **本站那一跳由本站自己观测**：TLS 版本与套件、
  对端证书到期日与剩余天数、以及 hub `Date` 头与本地钟的偏差，判据直接复用入站验签的
  `VerifyPastSkew`/`VerifyFutureSkew`，所以面板不可能再说「时钟没问题」而隔壁正在拒收 hub 回调。
  ③ **三态**（通过/注意/失败）+ 失败原因给一个稳定 token（`http_key` 与 `dns` 的修法完全不同，
  老插件只留一句 exception 文本），GnuTLS 全文折进「原始内容」，摘要只留版本、最后保留的套件与断言行数。
  导出多一份机器可读 JSON（解释过的腿 + hub 原样载荷）。

**`enabledFeatures` 能力声明**

- legacy：hello 里按 `option('require_verification')` 与 `option('invitation_codes_for_union_enabled')`
  追加两项；后者由邀请码插件的启用/停用直接写 true/false（MUAlliance/invitation-codes callbacks.php:23-28），
  语义就是「本站注册要不要邀请码」。
- SkinNexus：`unionBlacklist` 一直有；`emailVerification`、`invitationCodesForUnion`、`unionOAuth2`
  现按请求读 `require_verification` / `invite_required` / `union_enable_oauth2`，与老站一样改完即生效，
  不缓存成启动时的快照。

</details>

### 3.2 Union 签名入站请求

入站请求体最多 16 MiB，以容纳超过 1 MiB 的 `remapped_uuid` 批次（已覆盖 16,000 对 UUID）。
数据库在同一事务内分批锁定和更新映射，按原始键排序后依次判定冲突。已占用的目标、无本地角色的来源和无效映射均计入跳过数。整批 SQL 共用 60 秒预算。服务端数据库中，账号删除、删角与重映射先按角色 ID 升序锁角色，再按 UUID 升序锁映射。重映射若发现锁定时的归属集合已变，回滚并有限次重试整个事务。SQLite 文件库在事务开始时取得写锁。
验签仍按原始请求体、时间戳、nonce 的顺序拼接。推送和定时轮换共用同一密钥版本，过期的拉取结果不会覆盖新版本。

**2026-12-31 协议侧 delta（已取证，未改代码）**：

- **SigV2 缺口**：上游 `yggdrasil-connect` `e3a672a`（2026-12-24）的入站验签（`src/Middleware/UnionHostVerify.php:51-103`）已只认
  `X-Message-Signature-V2`，并要求 `X-Union-Audience` 等于本站后端代码；签名载荷为
  `json_encode(['bs-union-host-request-v2', strtoupper($request->getMethod()), $request->getRequestUri(), $audience, (string)$request->header('Content-Type',''), (string)$timestamp, $nonce, hash('sha256', $request->getContent())], JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE)`，RSA-SHA256；
  nonce 改用 `Cache::add(..., 60)` 原子防并发重放，时间窗 `-10s..+30s`。SkinNexus `internal/union` 的入站验签仍是 V1 三头方案；
  **若 MUA hub 同步切到 V2，我方入站验签会 403**。后续升级需补 V2 验签（规范化 method/URI/audience/Content-Type/body 哈希）、
  `X-Union-Audience` 配置项与原子 nonce 防重放，并保留 V1 兼容窗口。
- **`serverRoutes`（authlib-injector `79a08e6`，2026-12-26，PR #303）**：元数据可选返回 `serverRoutes` 映射；未返回时新客户端回退
  `<ALI>/authserver`、`/sessionserver`、`/api`、`/minecraftservices`。我方 `server/internal/ygg/http.go:222` 下发
  `X-Authlib-Injector-API-Location`（`/api/yggdrasil`）且三个旧前缀均已挂载，回退路径无需改动；`serverRoutes` 与
  `minecraftservices/player/certificates` 属可选升级项，不是当前兼容缺口。

## 4. 取舍与偏差（blessing 1:1 口径）

兼容主干——Yggdrasil 全量、OIDC/yggc、CustomSkinAPI、USM、邀请码、衣柜、改密与吊销、
找回密码、认证限流、迁移导入器、材质举报与彻底删除——已逐项达成，落地时间与实现细节见
[`CHANGELOG.md`](CHANGELOG.md)。本节记录与老站的**刻意差异**与**已知偏差**，不再复述完工历史。

| 项 | 状态 | 说明 |
|---|---|---|
| 邮箱验证门 | 🔧 语义（2026-11-12 起管两侧） | 网页侧 403 门就位；开门顺序必须是「看未验证计数 → 配发信 → 设宽限 → 开门」（深说见下） |
| `uploadableTextures` 按能力位裁剪 | 🔧 取舍 | 恒答 `skin,cape`，与不按类型设限的上传一致；按位裁剪要先重做权限模型，不算缺口（深说见下） |
| 纹理广场 · OAuth 社交登录 · API PAT 面 · 积分商城 · `/api` 根装饰 | ➖ 超出兼容范围 | 老站的增强面，不在「协议与数据可直迁」的口径内（站内通知另见下） |
| 站内通知 | 🔧 语义 | 我方是处置决定的留痕收件箱：90 天保留、拉取式未读角标，不做评论/@ 等社交流 |
| 删除材质后已下发的纹理 URL | 🔧 取舍 | 删除保证源站停供 + 留证，**不保证**旧缓存副本失效——hash 即 URL，无法主动失效（深说见下） |
| 私有材质的渲染面 | 🔧 偏差备案（2026-11-04 起） | 私有渲染仅作者/管理员可取；旧直链对匿名访客变 404（深说见下） |
| 新站初始化 | 🔧 偏差备案（2026-11-04 起） | 一次性安装令牌 + `POST /api/v1/setup`；装好永久 404，向导是一扇门不是开关（深说见下） |
| 全站安全响应头 | 🔧 取舍（2026-11-04 起） | CSP/防嵌/Referrer/Permissions 全带；CSP 刻意允许 `unsafe-inline` 保住三项自定义能力（深说见下） |
| 违规内容地址的解禁面 | 🔧 取舍 | 违规彻底删除进墓碑，上传收口拒绝回传，私有导入也拦；解禁只有数据侧一途（深说见下） |
| 行 id 不复用 | 🔧 偏差备案 | 四引擎保 id 单调；MariaDB InnoDB 计数器理论可回收，未复现只备案（深说见下） |
| 「换肤必须先入柜」 | ➖ 不复刻 | 拍板：那是老站 UI 流程而非数据约束，强加会破坏已验收的 setSkin 直连；衣柜按收藏集合上线 |
| 认证限流返回 429 | 🔧 偏差备案 | legacy 契约从未定义限流；只追加 TooManyRequests，冻结的错误体形状不变，阈值面板可调 |
| 两步验证（2FA）与登录设备 | 🔧 加性行为（2026-12-21 起） | 仅对在网页开启 TOTP 的账号生效：启动器密码栏填「原密码 + 当前 6 位验证码」（直接拼接、无空格、不接受备用码、refresh 不变）；未开启的账号交互与现行完全一致（深说见下） |
| 人机验证（验证码） | 🔧 加性行为（2026-12-21 起） | 默认关闭；开启后注册/密码登录/找回密码需带 `X-Captcha-Response` 令牌，校验失败或不可用一律拒绝；不影响 Yggdrasil 与已登录会话（深说见下） |
| 第三方登录 | 🔧 加性行为（2026-12-21 起） | 不内置任何提供商；由声明 `login:provider` 的插件提供，核心负责 state/PKCE/回调校验/账号规则/2FA/审计；首次登录建无密码账号（可找回密码设密），不按邮箱自动绑定（深说见下） |
| 通行密钥（Passkey / WebAuthn） | ✨ 加性功能（2026-12-21 起） | 默认关闭的增强面，不属于老站协议：仅新增 `/api/v1/me/passkeys*` 与 `/api/v1/login/passkey/*` 网页接口，不改 Yggdrasil 与老站任何端点（深说见下） |
| 老站 `password` 列为空的账号 | 🔧 偏差备案（2026-11-07 起） | 空摘要一律先拒；空密码列不再能用任何密码登录，需找回密码或管理员代设（深说见下） |
| `skinDomains` 带端口条目 | 🔧 偏差备案（2026-11-09 起） | 为带端口条目追加去端口孪生（只增不改）；无端口部署输出一模一样（深说见下） |
| `skinDomains` 条目的大小写 | 🔧 偏差备案（2026-11-13 起） | 为条目追加小写孪生（只增不改）；另归一 `bs_root` 消重复行（深说见下） |
| `uploadableTextures` 属性的签名 | 🔧 已知偏差（取证 2026-11-07） | 唯独该 property 不签（恒值无授权信息）；补齐属客户端可见 wire 面变更，不动（深说见下） |
| `api/profiles/minecraft/{name}` 别名、`minecraftservices/publickeys` | ➖ 不复刻 | 旧站自身 404，平价即可 |
| 维护模式下的协议端点 | 🔧 偏差备案（2026-12-21 起） | 站长手动开维护且勾「同时停用游戏协议」时，游戏/纹理端点回 503；Yggdrasil 沿用冻结错误体 `ForbiddenOperationException`（深说见下） |

<details>
<summary>§4 表注：各项的完整行为描述、背景与「行为变化要记账」——升级/迁移前读这里</summary>

- **邮箱验证门**：`email_verified` 字段、发信验证链路与 join 门禁就位（面板 `require_verification`，
  默认关；`email_verify_grace_days` 给新号宽限期）。这道门现在**同时拦网页**：宽限一过，
  未验证账号的用户中心、上传、衣柜、角色、举报、通知与管理面板一律 `auth.email_verify_required`(403)，
  公开浏览按游客照常；只有 permission=2 的超管不受限，因为修发信与人工标记已验证都只能由他做。
  **行为变化要记账**：已经在用这道门的站点升级后，未验证的老账号会从「能逛网页、只在服务器门口被拒」
  变成「网页也被拒」，而 blessing 迁移进来的账号 `email_verified` 基本都是 0——上线顺序必须是
  先看运行状态里的未验证计数、再配好发信、再设宽限、最后开门。迁移本身仍不带验证状态，
  人工代设仍是唯一途径。
- **`uploadableTextures` 按能力位裁剪**：本站恒答 `skin,cape`（`server/internal/ygg/models.go:103`），
  且与事实一致——上传不按类型设限（`type` 只校验 `skin|cape`）。老站可按用户能力逐位裁剪，
  前提是有按位能力位；本站 `permission` 是整型档位（0 普通 / >0 管理员 / -1 封禁，
  `server/internal/store/web.go:151`），要做「站长关掉披风上传」得先重做权限模型，不属兼容缺口。
- **站内通知**：老站是逐用户站内信 + 永不过期的链接；我方是**处置决定的留痕收件箱**
  （举报成立/驳回、材质下架与解除违规、封禁与解禁），90 天保留、拉取式未读角标，
  不做评论/@ 等社交流。
- **删除材质后已下发的纹理 URL**：`/textures/{hash}` 只查磁盘、不校验行与可见性，
  且响应是 `max-age=31536000, immutable`。删除保证**源站停止供源**并保留取证记录，
  不保证浏览器/中间缓存/CDN 上的旧副本失效（hash 即 URL，无法主动失效）。
  加每请求 DB 校验会推翻纹理分发的性能模型，故不做。
- **私有材质的渲染面**：老站的头像/渲染路由不查可见性，`/avatar/{tid}` 与详情页 WebGL 用的
  `/texture-render/{hash}` 谁都能拿（tid 可枚举）。我方现在按「作者本人或管理员」放行，
  私有渲染回 `private, no-store` + `Vary: Cookie` + `X-Robots-Tag: noindex`。
  **行为变化要记账**：以前发出去的私有头像/渲染直链现在对匿名访客是 404，被 CDN 缓存过的旧副本
  仍会存活到过期（与上面「删除材质后已下发的纹理 URL」同一局限）。按内容地址直取原始文件的
  `/textures/{hash}` 与 `/avatar/{hash}` 不变——那是能力地址模型，不是可枚举入口。
- **新站初始化**：老站空库直接开注册，谁先到谁当管理员。我方未初始化时启动生成一次性安装令牌
  打进日志，`POST /api/v1/setup` 必须带它（`SKIN_SETUP_TOKEN` 可固定），占位与建号同事务、
  并发只有一个超管。装好之后端点永久 404，向导是一扇门不是开关。
- **全站安全响应头**：页面与 API 统一带 CSP/`X-Frame-Options: DENY`/`Referrer-Policy`/`Permissions-Policy`。
  CSP 刻意允许 `script/style 'unsafe-inline'`：站长自定义 CSS/JS、主题包、插件包都是这个能力的使用者，
  nonce 化等于砍掉三项功能。`/plugin-assets/` 是唯一允许被本站 iframe 的前缀（`SAMEORIGIN` +
  `frame-ancestors 'self'`），其余一律拒绝被嵌；插件/主题 HTML 文档另带 `Sandbox: allow-scripts allow-forms`，
  落到不透明源里拿不到 cookie。反代在站点前时以站点自身响应为准，覆盖需反代显式改写。
- **违规内容地址的解禁面**：判定违规（`moderation='violation'`）后彻底删除的材质，其内容地址进墓碑
  并被上传收口点拒绝，任何人都传不回来，私有导入也一样（私有副本可穿，放行等于留后门）。
  **撤销误判只有数据侧一途**：面板不提供墓碑视图，因为解禁必须指明是谁撤销了谁的判定，
  而那需要整套处置历史界面而非一个按钮。老站没有等价物（它根本没有彻底删除）。
- **行 id 不复用**：`textures/users/players` 的行 id 会被举报、墓碑、衣柜长期按 id 引用，
  回收即错配。SQLite 靠 `AUTOINCREMENT`（新装走 DDL，已装库在启动时幂等重建）；
  MySQL `AUTO_INCREMENT`、PostgreSQL `BIGSERIAL` 本就不回退。**MariaDB 的 InnoDB 计数器不持久化**，
  重启后按 `MAX(id)+1` 重算，理论上仍可回收——本机无 docker，未复现，只备案。
- **老站 `password` 列为空的账号**：老站的摘要比较里，「未计算的 method」返回空串，
  碰上 `password` 列也是空串时**相等即通过**——空密码列等于任何密码都能登录。本站现在一律先拒
  空摘要（`server/internal/auth/password.go` 的 `verifyLegacyOne`，断言在
  `server/internal/auth/empty_stored_test.go`）。**行为变化要记账**：`password` 列为空的迁移行
  不再能用任何密码登录，需走找回密码或由管理员代设；这与「空密码可登录」的老站行为是刻意偏差，
  那条行为本身是个洞不是兼容面。
- **`skinDomains` 带端口条目**：authlib-injector 一类客户端把纹理主机与 `URI.getHost()` 比对，
  而 `getHost()` **不含端口**，所以列表里 `site.invalid:8443` 这种条目永远匹配不上——
  账号能登、皮肤静默不加载。本站现在为每个带显式端口的条目**同时发布去端口孪生**
  （`server/internal/ygg/http.go` 的 `portlessTwin`，测试 `skindomains_test.go`）。**只增不改**：
  已发布的条目一字不动、位置不变（孪生追加在快照之后），无端口的部署输出一模一样；
  能看见差异的是 `skinDomains` 数组变长这一件事。
- **`skinDomains` 条目的大小写**：客户端判白名单用 `String.equals` / `endsWith` / `startsWith`，
  **全部大小写敏感**，而它从纹理 URL 里读主机用的 `URI.getHost()` 保留 URL 原本的大小写
  （`SkinWhitelistTransformUnit.java:65-69,94`）——配置写 `Example.COM`、纹理从
  `https://example.com/…` 出，就一条都匹配不上：账号能登、皮肤静默不加载。本站现在为每个条目
  **同时发布小写孪生**（`server/internal/ygg/http.go` 的 `domainSpellings`，测试
  `skindomains_case_test.go`）。**只增不改**：已发布的条目一字不动，只在小写形式不同时多发一条，
  全小写的部署输出一模一样；刻意不折叠，因为折叠会删掉大小写混合的纹理主机今天还能命中的那条。
  同轮把联盟服务器列表交给面板前先归一 `bs_root`（`union.CanonicalRoot`：小写 scheme/host、
  去凭据/查询/片段、去尾部 `/authserver`、保路径与端口），一个站的多种拼写不再渲染成重复行与重复 Vue 键。
- **`uploadableTextures` 属性的签名**：本站每条 property 都签（`textures` 与 `signatures.textures`
  成对），**唯独 `uploadableTextures` 不签**——值恒为 `skin,cape`，与本站不按类型设限的上传策略一致，
  所以它不携带任何需要证明的授权信息。参考实现的两侧（yggdrasil-connect `Profile.php:90-96`、
  AsterYggdrasil `properties.rs:66-71`）是逐条签所有 property。该偏差保持现状：补齐签名会改变
  客户端可见的 wire 面，只有具备启动器兼容性证据时才作为独立协议变更评估，不混入常规维护。
  出处：仓库外 `analysis/g10-e3-protocol-surface.md`。
- **维护模式下的协议端点**：维护模式是站长手动开关（面板「站点维护」或 CLI `maintenance on`），
  不是老站的行为。默认 `maintenance_block_protocols` 关闭时只挡网页与站内 API，`/api/yggdrasil/*`、
  `/textures/*`、`/avatar/*`、CustomSkinAPI 等游戏面照常，玩家进服不受影响；站长勾选第二个开关后
  协议端点一并回 503，其中 `/api/yggdrasil/*` 沿用冻结错误体
  `{"error":"ForbiddenOperationException","errorMessage":"<本地化提示>"}`
  （HTTP 503、`Cache-Control: no-store`），其余协议端点回 503 纯文本。
  管理员（带 `skin_session` 且 `permission>0`）不受维护门限制。
- **两步验证（2FA）与登录设备**：网页「个人资料 → 账号安全」开启 TOTP（RFC 6238：HMAC-SHA1、6 位、
  30 秒、允许 ±1 步时钟漂移），确认时一次性给出 10 个备用码（单次有效，仅网页可用）；密钥密文落库
  （AES-256-GCM，密钥盒用 `account-secrets.key` 或 `SKIN_PLUGIN_SECRET_KEY`），已用步号防同码重放。
  **启动器语义（加性）**：开启 TOTP 的账号在 `authserver/authenticate` / `signout` 的 `password`
  字段里按「原密码 + 当前 6 位验证码」直接拼接（末 6 位须全为数字，中间不加空格；原密码仍按既有
  12 算式 + argon2id 校验）；备用码不接受，`refresh` 不需要密码、照常工作。失败仍是 403
  `ForbiddenOperationException` 与冻结的 `{error,errorMessage}` 形状，只有 `errorMessage` 换成
  本地化提示（`ui.yggTotpHint`，含拼接规则、不回显密码或验证码）；失败计数写共享限流键
  `2fa:<uid>`，与网页 2FA 登录同一把锁（锁定期满后 429 `TooManyRequests` + `Retry-After`）。
  未开启 TOTP 的账号走原路径，契约测试零改动。逃生口：管理员面板「重置两步验证」（审计
  `user_2fa_reset`）与 CLI `disable-2fa <email|nickname|uid>`（审计 `cli_disable_2fa`）。
  网页侧：密码通过后不建会话，改发 5 分钟一次性挑战（`skin_2fa` cookie 仅限 `/api/v1/login/2fa`，
  5 次错码作废）；登录设备列表只展示会话摘要前 16 位，可按条撤销或退出其他设备；敏感操作可要求
  10 分钟内重新验证密码（+ TOTP 码）。
- **人机验证（验证码）**：默认关闭（`captcha_provider=none`），站长在面板「验证码（人机验证）」组
  选择 Cloudflare Turnstile / hCaptcha / reCAPTCHA v2（可选隐形）并填好两个密钥后生效，口径对齐
  NextSkin ADR-0038：服务端 `siteverify` 校验失败即拒绝（fail-closed）；令牌被拒或服务商报告的主机名
  与 `site_url` 主机名不符 403 `captcha.failed`，服务商不可达、响应异常或本站密钥被拒 503
  `captcha.unavailable`，缺 `X-Captcha-Response` 头 400 `captcha.required`，校验在认证限流与写库之前。
  仅作用于注册、密码登录、找回密码三个网页入口（`/api/yggdrasil/*` 等游戏协议与已登录会话不受影响，
  老站无此门）；`/api/v1/site-config` 仅在启用时下发服务商/站点密钥，CSP 按服务商自动追加源。
  逃生口：CLI `disable-captcha`（审计 `cli_disable_captcha`，保留已存密钥）。
- **第三方登录**：核心不内置任何提供商，只提供插件接口（`login:provider` + manifest `login` 块，
  详见 [`plugin-spec.md`](plugin-spec.md) §10.6），社区插件负责拼授权地址与用 `skin.net.post` 换身份。
  回调固定为 `{siteurl}/api/v1/auth/external/{plugin}/{provider}/callback`；state 与
  `skin_ext_state` cookie 绑定、单次消费、10 分钟有效，PKCE S256 verifier 加密存储。
  首次登录需提供商返回可用邮箱且站内未占用（**绝不按邮箱自动绑定**已有账号，提示先用原方式登录再到
  个人资料绑定），受邀请码、`regs_per_ip` 与注册 guard 约束；新账号 `password_algo='none'`，
  密码登录不可用，可走「忘记密码」设密。绑定需已登录且 10 分钟内通过密码复核；解绑最后一个登录方式
  被拒（409 `external.last_method`）；插件停用只隐藏入口、卸载才删绑定与待处理 state。
  开启 TOTP 的账号登录后仍进两步验证；老站无此接口，不属兼容缺口。
- **通行密钥（Passkey）**：默认关闭（`passkey_enabled=0`），启用要求站点地址为 https 主机名
  （本机调试允许 `http://localhost`，IP 地址站点拒绝）；RP ID 绑定 `site_url` 的主机名，换域名后
  旧凭据失效需重新登记。登记走 `POST /api/v1/me/passkeys/register/begin|finish`（需 10 分钟内密码
  复核；resident key required、attestation `none`、UV required），另提供列表、重命名（PATCH）、
  删除（DELETE）；`skin_pk` cookie 绑定 5 分钟单次 ceremony，凭据 ID 全局唯一（冲突 409
  `passkey.duplicate`）。登录走 `POST /api/v1/login/passkey/begin|finish`（匿名，按 IP 限流与失败
  锁定，discoverable 断言 `userHandle` = uid 8 字节大端）：登记与登录都要求用户验证（UV），断言通过 UV 后**跳过 TOTP**（不带 UV 的断言被拒、不发会话），仍过封禁（403
  `auth.banned`）与 `auth.login.check` guard；签名计数必须前进，否则拒绝（401
  `passkey.verification_failed`）并写审计 `passkey_clone_detected`。删除最后一个登录方式被拒
  （409 `passkey.last_method`，无密码且无第三方绑定时）；管理员可在用户管理重置（`DELETE
  /api/admin/v1/users/{id}/passkeys`，审计 `user_passkeys_reset`）。启动器 / Yggdrasil 契约零改动，
  老站无此功能，不属兼容缺口。

</details>
