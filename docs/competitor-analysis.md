---
description: "SkinNexus 竞品源码分析：blessing / Drasl / chrly / Armorial（原 HRPAuth）/ AsterYggdrasil / element-skin 等的能力矩阵、品类缺口与可借鉴的工程纪律。"
---

# 竞品源码分析

> 结论先行：功能面没有一家对手同时具备我们手里的四件套；真正的品类缺口已收窄为
> **对象存储/CDN ＞ 长期发布工程（多架构/Release 二进制/checksums）**，账号安全只剩邮箱二要素/独立恢复密钥等边角。
>
> 取证口径：浅克隆到 `refs/`（不入库）后源码 grep，格内 `文件:行` 为对方仓库内定位；
> 未找到写 `NOT FOUND`，不猜；「未取证」≠ 对方没有。README 宣称与源码不符处单独标注。
> 快照口径：2026-12-31（竞品列同批重新取证：AsterYggdrasil `0ce44d3d`、Armorial（原 HRPAuth）`5f91b80`、
> PigeonSkin `6256b9b`、blessing-skin-plugins `229f246`、yggdrasil-connect `4238e49`、Drasl `6557318` 等；
> SkinNexus 列在 HEAD `e69be84` 复核，覆盖率 2026-12-31 实测 66.1）。
> 历史快照见 git 历史。与 blessing 的协议兼容事实不在本文，见 [`compat-matrix.md`](compat-matrix.md) 与 [`migration.md`](migration.md)。

**许可证边界**：只吸收概念与公开协议事实；禁止复制、翻译改写 GPL/AGPL 竞品源码、译文或测试
fixture；引用一律注明对方路径与行号。

## 竞品名录

| 仓库 | 栈 | 许可 | HEAD | 一句话定位 |
|---|---|---|---|---|
| [blessing-skin-server](https://github.com/blessing-skin/blessing-skin-server) | PHP Laravel + MySQL | MIT | 2026-03-30 | 品类事实标准，生态与教程存量十年 |
| [Drasl](https://github.com/Unmojang/Drasl) | Go + SQLite/MySQL | GPL-3.0 | 2026-12-15 | Go 自托管同类，工程纪律标杆 |
| [chrly（Ely.by 皮肤系统）](https://github.com/elyby/chrly) | Go + Redis | Apache-2.0 | 2024-07-09 | 在役最大 Yggdrasil 生态的皮肤单件，纹理签名见长 |
| [Armorial（原 HRPAuth）](https://github.com/CoreMatch/HRPAuth) | Go + MySQL + Redis | AGPL-3.0 | 2026-12-20 | 认证核心 + OAuth2 中心，MFA 全家桶；Yggdrasil/皮肤面已拆出 |
| [AsterYggdrasil](https://github.com/AsterCommunity/AsterYggdrasil) | Rust（actix-web 4.25 + SeaORM + utoipa）+ Vue | MIT OR Apache-2.0 | 2026-12-30 | 2026 下半年新入场的全栈 Yggdrasil 服务端（beta.6） |
| [element-skin](https://github.com/water2004/element-skin) | Go + PostgreSQL + Redis + Vue 3 | MIT | 2026-10-25 | 功能面广，覆盖率闸 90% |
| [vSkin](https://github.com/iJunecn/vSkin) | Python FastAPI + Vue 3 + SQLite | GPL-3.0 | 2026-05-29 | 基本停更，反面教材价值为主 |
| [PigeonSkin-Server](https://github.com/Pigeon-Server/PigeonSkin-Server) | Cloudflare Workers + D1 + R2 + Queues + DO | Apache-2.0 + NOTICE 分层 | 2026-12-16 | 新入场者，已占通用搜索结果位；搜索发现/IndexNow 见长 |
| [KØRA（原 vitra）](https://github.com/kelcum/vitra)、[neoskin-dotnet](https://github.com/KnightBlood/neoskin-dotnet)、[mythic-mirror](https://github.com/Mythicove/mythic-mirror)、[valhalla](https://github.com/MineLittlePony/ValhallaSkinServer) | Tauri 2 / .NET 10 Native AOT / Go / Python Litestar | 无 LICENSE / 无 LICENSE / ELv2 / AGPL-3.0 | 见「2026-12-31 增量快照」 | 邻近形态：启动器、BS 重写、私有服后端、HDSkins 模组服务器 |
| [LittleSkin premium-verification](https://github.com/xuckee/premium-verification) 等生态件 | PHP | AGPL/GPL | 见仓 | CN 事实标准的正版资格校验件 |

## 总判断

- **功能面**：SEO 服务端渲染体系、启动器深链兼容、材质生命周期闭环（像素定模型 → 违规处置 →
  引用清点后彻底删除并留证）、签名插件市场与任务运行器——没有一家同时具备，我方四项皆有。
  差距不在功能列表，在**对象存储/CDN**与**长期发布工程**（无多架构镜像、无 Release 二进制/checksums）。
- **品类缺口（按量级）**：
  1. 对象存储 + CDN 刷新——各家全无（§矩阵首两行；AsterYggdrasil 已有 local/s3/minio 驱动但我方仍未做）。我方以 `immutable` + 可改写 URL 的插件
     filter 换取 5182 RPS 的纹理分发，代价记在 `compat-matrix.md` §4。
  2. 账号安全深度——Armorial 一家拉满并经源码核验（TOTP / WebAuthn·passkey / 邮箱二要素 / 恢复密钥）；
     SkinNexus 2026-12-21 已补入 TOTP + 10 个一次性恢复码、WebAuthn 通行密钥、登录设备列表、敏感操作复核、
     可选验证码与 Yggdrasil 密码+验证码拼接；其余各家仍停在「密码 + 邮箱验证」层面（§重量级补录）。
     仍落后 Armorial 的是**邮箱二要素与独立恢复密钥**。
  3. 不挂 authlib-injector 的接入面（services / discovery / certificates 族）——Drasl 整族挂载、
     AsterYggdrasil 挂 `minecraftservices/publickeys`；chrly `/textures/signed` 是同一方向的另一种形态。
     我方可选按服接入已落地（默认关），仍不挂 Drasl 式 `/publickeys` 证书族。
- **伪需求**：签名密钥轮换（authlib-injector 无轮换消费路径，规范亦不建议换 key）、像素级材质
  hash（与 blessing 迁移字节对账冲突，`internal/migrate/scan.go:66-80`）、three.js 全景首页
  （伤 LCP 与 SSR 优势冲突）、引入 Redis 作为必需组件（PostgreSQL 已是一等可选引擎，单站规模无需 Redis）。
- **已补的历史缺口**：邮箱验证流与站内通知中心（2026-11-02）；账号安全家族、按服接入、IndexNow 台账、
  统一运维 CLI、诊断包、维护模式（2026-12-21/31）。

## 能力矩阵

图例：✅ 有并可用 · ⚠️ 有但残缺/有坑 · ❌ 确认没有 · — 不适用 ·「未取证」本次没查。

### 材质与存储

| 能力 | SkinNexus | element-skin | vSkin | blessing | Drasl |
|---|---|---|---|---|---|
| 对象存储抽象（S3/OSS/COS） | ❌ 本地盘 `texture/pipeline.go:64-73` | ❌ `service/texture/storage.go:24-33` | ❌ `texture.py:20-21` | ⚠️ 有驱动开关、无云适配器（`config/filesystems.php:54-57`） | ❌ 本地盘 `common.go:476-509` |
| CDN 失效/刷新调用 | ❌ `cdn_enabled` 只管真实 IP（`main.go:240-256`） | ❌ | ❌ | ❌ `cdn_address` 只改前端资源域名（`config/options.php:45`） | ❌ |
| 内容寻址 URL + `immutable` | ✅ `main.go:1061,1370-1373` | ⚠️ Nginx 直出、Go 不发缓存头（`profile.go:30-34`） | ⚠️ 头声明基址与挂载点不一致（`yggdrasil_routes.py:58-59` vs `:109-112`） | ✅ `routes/static.php:8` | ⚠️ 内容寻址但 web 解析发 no-cache（`front.go:1200-1206`） |
| 删除：行 + 文件 + 引用计数 | ✅ `account/delete.go:47-51` + `store/texdelete.go:179-245` | ❌ 只删行，`DeleteFile` 零调用（`service/texture/admin.go:150-195`）→ 文件永久堆积 | ❌ 只删行不计数（`texture.py:71-85`） | ✅ 计数为 1 才删（`SkinlibController.php:337-356`） | ✅ `DeleteSkinIfUnused`（`common.go:627-655`） |
| 删除留证（墓碑） | ✅ `migrations/*/0019_texture_tombstones.sql` | ❌ | ❌ | ❌ 举报行留着但 tid 悬空（`ReportController.php:115-124`） | ❌ |
| 删除并发收敛 | ✅ 按 hash 串行：进程内队列 + 引擎咨询锁（MySQL/PG `SessionLock`、SQLite 进程内队列），上传与删除共用，5s 预算（`texdelete.go:42-157`） | ❌ | ❌ | ❌ 举报处置 delete 跳过引用计数守卫（`ReportController.php:112-113`） | ⚠️ 依赖 SQLite/WAL 串行化 |
| 手臂模型来源 | ✅ 像素判定（`texture/model.go:36-55`），客户端声明仅建议值 | ❌ 采信表单（`profile/store.go:24-29`） | ❌ 表单原样入库（`site_routes.py:158`） | ❌ 表单枚举（`SkinlibController.php:206`） | 未取证 |
| 旧 22×17 披风补边 | ✅ 新上传补边、存量不改写（`pipeline.go:215-262`） | ❌ 收下不归一（`storage.go:82-84`） | ❌ 同（`image_utils.py:23`） | ❌ 直接拒收（`SkinlibController.php:234,255-256`） | 未取证 |
| 违规处置状态化 | ✅ `textures.moderation` 列 + UPDATE 拦截（`store/skinlib.go:390-396`）；硬删后按 `type+hash` 的 violation 墓碑拦截重传（`store/web.go:374-389`）；共存行仍各自按行处置 | ❌ 仅 `is_public`，可无门槛转回公开（`management.go:55-63`） | ❌ 无管理端材质路由（`admin_routes.py:39-286`） | ⚠️ 行删了重复检查就放行（`SkinlibController.php:282-291`） | 未取证 |

### 契约与工程纪律

| 能力 | SkinNexus | element-skin | vSkin | blessing | Drasl |
|---|---|---|---|---|---|
| 错误体带稳定 code | ✅ `{error, code, message}` + 码目录（`adminapi/errors.go:28-35`、`i18n/codes.go`） | ✅ 三元组 + 18 值闭合枚举、不含文案（`util/response.go:18-37,107-124`） | ❌ 只有人话（`site_routes.py:168`） | ❌ 粗粒度整数 0/1/2（`app/helpers.php:27-46`） | 未取证 |
| 错误契约被机器强制 | ✅ AST 闸（`errorgate/errorgate.go` + 测试） | ⚠️ 未见对应闸 | ❌ 无 CI | ❌ | 未取证 |
| 覆盖率阈值 | ⚠️ 地板 45.0（2026-12-31 实测 66.1）`.github/workflows/ci.yml:35-53` | ✅ 硬阈值 90%（`docker-publish.yml:75-83`） | ❌ | ⚠️ 上传 Codecov 不设阈值（`CI.yml:78-85`） | 未取证 |
| 集成测试真库矩阵 | ✅ 六腿 MySQL 8/5.7 + MariaDB 11.4/10.11 + PG16 + SQLite 文件库（`ci.yml:109-216`），另 `serveraccess-e2e`、`race`（`:67-100`） | 未取证 | ❌ 无 CI | ⚠️ PHPUnit 矩阵 | ✅ SQLite/MySQL 双后端 |
| 前端测试/lint 门禁 | ✅ 单测（`node --test`）+ 双语/错误码一致性 + 构建 + `npm audit --audit-level=high`（`ci.yml:218-257`）；无独立 lint | ⚠️ 有配置无 job | ⚠️ 同 | ✅ `yarn lint + fmt:check + type:check` | 未取证 |
| 公共配置白名单 | ✅ 12 顶层键 + 条件 `captcha` 的显式白名单（`webapi.go:680-728`） | ✅ 17 键列举并校验数量（`publicsite/public.go:64-69`） | ⚠️ 白名单内联大 handler | ✅ 4 键（`HomeController.php:35-40`） | ❌ 模板直读 Config |
| env 唯一清单 + 未知变量告警 | ✅ `config/env.go` AST 双向对齐 + `check-docs.mjs` | ❌ | ❌ | ❌ | ❌ |
| 迁移前自动备份 | ⚠️ SQLite 启动迁移前自动快照（保留 3 份，失败拒迁）+ `backup` CLI；MySQL/PG 只 WARN 并打印导出命令（`internal/backup/backup.go:38-87`、`migrate_boot.go:33`） | 未取证 | 未取证 | ⚠️ 依赖手工 | ✅ 默认开（`db.go:273-289`） |
| 未实现诚实返回 501 | ✅ 宁可不注册（Union 关闭 = 全 404）；维护模式显式 503 `maintenance.site` | 未取证 | 未取证 | 未取证 | ✅ `discovery.go:185-188`，文档显式标未实现 |
| 多前缀挂同一 handler | ✅ 单 mux 分面（`mount_compat.go:24`） | 未取证 | 未取证 | ⚠️ 三张路由表 | ✅ `""`、`/auth`、`/authlib-injector/authserver` 三前缀（`main.go:396-438`） |

### 账号、内容与生态

| 能力 | SkinNexus | element-skin | vSkin | blessing | Drasl |
|---|---|---|---|---|---|
| 邮箱验证流 | ✅ 发信 + 点击消费 + 宽限期 + 两侧验证门（`webapi/email_verify.go`、`internal/verifygate/`） | ✅ Redis 码 TTL300 + 重发限流（`verification.go:100-121`） | ✅ SQLite 码 TTL300 | ⚠️ 验证链接永不过期（`SendEmailVerification.php:15`） | ❌ 邀请码注册（`main.go:673-722`） |
| 找回密码令牌强度 | ✅ 单次消费 + 摘要存储 + 失败合并（`webapi/password.go:125-139,203-230,248-279`） | 未取证 | 未取证 | ✅ 1h 过期 + IP 节流（`AuthController.php:270-294`） | 未取证 |
| 站内通知中心 | ✅ 通知表 + 通知页 + 未读筛选，并新增安全类 kind（TOTP 重置、通行密钥增删、外部身份绑定）（`webapi/notifications.go`、`NotificationsPage.vue`） | ✅ notices/receipts/targets 三表 | ❌ | ✅ `notifications` + SiteMessage | ❌ |
| 皮肤库检索 | ⚠️ 关键词 LIKE description、2 排序（`store/skinlib.go:46-160`）；`?q=` 深链与 SearchAction 已对齐，检索算法未变 | ✅ hash/名称/上传者 + 游标分页（`library.go:41-101`） | ❌ 仅分页 | ⚠️ 任意 sort 列直进 orderBy（`SkinlibController.php:69-71`） | 未取证 |
| 服务端渲染内容页 | ✅ 首页 + 详情页 + llms.txt + sitemap + 可选 IndexNow（默认关，台账 + 退避重试；`internal/indexnow/`） | ❌ SPA 壳 | ❌ SPA 壳 | ⚠️ Twig 壳 | ⚠️ Go 模板整页，SEO 未取证 |
| 服务端材质渲染 | ✅ Go 立方体光栅带版本号（`internal/avatargen/avatargen.go:39-46`，`RenderVersion="5"`） | ❌ 仅客户端 WebGL | ⚠️ 仅截脸 | ✅ 独立包 + WebP 协商 + 缓存（`TextureController.php:61-79`） | 未取证 |
| 签名插件市场 / 任务运行器 | ✅ Ed25519 签名包 + 注册表 + 持久任务 lease + 死信任务删除/批量重试 | ❌ | ❌ | ⚠️ 目录制无签名链 | ❌ |
| 正版账号绑定 | ❌ 仍无 Microsoft/Xbox Live 登录；新增通用第三方登录插件接口（`login:provider`，不内置任何提供商） | 未取证 | ⚠️ 仅微软 OAuth 登录 | — | ❌ 无 MSA/XBL/XSTS |
| `/publickeys` + 证书族 | ❌ 未挂（元数据 `signaturePublickey`，authlib 口径） | 未取证 | 未取证 | ❌ | ✅ 整族挂载（`main.go:454-470`） |

注（Drasl 证书族的消费方）：authlib-injector 对 `/publickeys` 与 profile key 都用本地实现回应
（`httpd/PublickeysFilter.java:40-61`、`ProfileKeyFilter.java:48-82`），真正消费者是**不挂 agent 的
原生客户端**（`-Dminecraft.api.*.host`），不是老启动器。

### 重量级补录（chrly / Armorial（原 HRPAuth））

只记实际取证的维度；未查维度不写格子。

| 维度 | SkinNexus | chrly（Ely.by） | Armorial（原 HRPAuth） |
|---|---|---|---|
| 纹理签名 | ✅ 自签（SHA1withRSA），公钥走元数据 `internal/ygg/signer.go:112-113` | ✅ `signer/signer.go` + `/textures/signed/{username}` + 公钥 DER/PEM 双端点 | —（Yggdrasil/皮肤面 2026-10-06 已拆出，`knowledge/0001`） |
| Mojang 兜底/代理 | ✅ `ygg_mojang_fallback`（默认开） | ✅ 代理 + worker 模式 UUID 解析（`api/mojang/mojang.go`） | — |
| 账号安全深度 | 密码（12 旧算式 + argon2id）+ 邮箱验证 + 失败锁定 + TOTP 与 10 个一次性恢复码 + WebAuthn 通行密钥 + 登录设备列表/撤销 + 敏感操作复核 + 可选验证码 + Yggdrasil 密码与验证码拼接；**无邮箱二要素、无独立恢复密钥** | — | ✅ TOTP / WebAuthn·passkey / 邮箱二要素 / 恢复密钥 / 验证码（`services/webauthn_service.go:18-40`、`controllers/user_security_controller.go:184-319` 等） |
| API 契约治理 | 错误码目录 + AST 闸；launcher 面 openapi.yaml（在插件仓） | — | ✅ HA-Contract 集中 OpenAPI + 错误码表（`controllers/api_response.go:16-101`） |
| 发布工程 | GHCR 单架构镜像（`:latest` + `:sha-<sha>`）+ PR 构建校验 + 六库矩阵/E2E/race/前端/文档/CodeQL/CodeQL；**无 Release 二进制/多架构/checksums** | Docker 镜像 | ✅ 6 平台二进制 + 多架构 manifest + digest 钉死 + 配置模板渲染（无 GitHub Release 步骤，仅 CI artifact） |
| 旧客户端兼容 | ✅ legacy/usm/CustomSkinAPI 路由 | ✅ `/skins?name=`、`/cloaks?name=` | — |
| 游戏服务端接入 | ✅ 可选「服务器接入」模块（默认关）：按服 hasJoined、白名单/封禁/进服时间线、租户配额、`verify-proxy`（`docs/server-access.md`、`internal/serveraccess/`） | ✅ `/textures/signed` 供服务端 API | —（HRPAuth-Spigot 不在本仓口径） |

注：Armorial（原 HRPAuth）的 Yggdrasil/皮肤面已不在本仓，仅按其 README 与 `knowledge/0001` 的拆分记录写「—」。

## 2026-12-31 增量快照

### 新入场直接竞品：AsterYggdrasil

`0ce44d3d`，tag `v0.1.0-beta.6`（2026-12-30），MIT OR Apache-2.0，Rust 2024 + actix-web 4.25 +
SeaORM + utoipa + rust-embed 单二进制；认证/邮件/任务/审计大量下沉到外部 AsterForge 依赖。
本轮只取 30 项维度对照，不重复整张矩阵。

| 维度 | AsterYggdrasil | SkinNexus |
|---|---|---|
| 对象存储 | ✅ `TextureStore` trait + `local`/`s3`/`minio` 驱动（无 OSS 专用）`src/config/yggdrasil.rs:483-509` | ❌ 本地盘 |
| CDN purge | ❌ 无主动失效，仅 Cache-Control/ETag 与进程内失效 | ❌ |
| 材质删除 | ✅ 单一网关 `asset/deletion.rs`（CI `check-texture-deletion-gateway.py` 强制）、行锁 + 引用计数、孤儿/预览清扫；无软删墓碑 | ✅ 引用计数 + 墓碑 + 按 hash 串行 |
| 违规处置 | ✅ 状态机 `Absent/Pending/Accepted/Rejected`；证据快照不随资产删；下架同事务释绑；pending 举报继承 | ✅ `textures.moderation` + 墓碑拦截重传 + 举报处置 |
| 材质模型 | ⚠️ 服务端只收客户端声明 `texture_model`，像素启发式仅前端上传预选 | ✅ 服务端像素判定 |
| 22×17 披风 | ✅ 补透明到 64×32（`upload/processing.rs:166-213`） | ✅ 新上传补边 |
| 错误契约 | ✅ 195 码（`src/api/error_code.rs`）；`ApiResponse {code,msg,data}`；Yggdrasil 独立映射层；OpenAPI→TS SDK 漂移 CI | ✅ 码目录 + AST 闸；无 OpenAPI SDK 漂移门禁 |
| 3D/预览 | ✅ 自研 CPU crate 渲染（PNG/WebP），后台任务 202 + Retry-After；前端自研 WebGL | ✅ 服务端 Go 光栅 + 版本号 |
| Yggdrasil 面 | ✅ `minecraftservices/publickeys` 公开；`player/certificates` 等受开关控制；无 `serverRoutes` | ⚠️ 无 `publickeys` 证书族、无 `serverRoutes`；ALI 头下发，旧路径回退兼容 |
| 账号安全 | ✅ 无 identifier passkey、launcher `client_token` 密封、access token 只存哈希；TOTP 仅见 Forge 回流字段 | ✅ TOTP/通行密钥/设备/验证码 全套自持 |
| 通知中心 / 插件市场 | ❌ 无站内通知中心；❌ 明确「not a plugin ecosystem」，仅 Forge 任务队列 | ✅ 通知 + 签名插件/主题市场 |
| SEO/SSR | ❌ 纯 CSR SPA，无 sitemap/robots/llms.txt/IndexNow/OG | ✅ SSR + sitemap + robots + llms.txt + 可选 IndexNow |
| 搜索 | ✅ FTS5 trigram / pg_trgm GIN / MySQL ngram FULLTEXT 派生索引 | ⚠️ LIKE 关键词 |
| 外部认证 | ✅ oidc/generic_oauth2/github/google/microsoft/qq，secret 密封 | ✅ 插件接口（不内置提供商） |
| 可观测/交付 | ✅ `/health/ready`、`/health/metrics`、OTLP、Grafana 面板、Helm+Kustomize、PWA、6 目标 Release + checksums + cosign、多架构 GHCR | ⚠️ `/metrics`（默认关）、诊断包；仅单架构镜像 |
| 迁移 | ⚠️ 离线跨库 plan/verify，无自动备份 | ✅ preflight→dry-run→import 迁移引擎 + SQLite 自动快照 |

对 SkinNexus 的参照：① 审核证据与 pending 举报钉住 blob、下架同事务释绑；② 显式引用计数 + CI 删除网关守卫；
③ 自研 CPU 渲染后台任务化（202 + Retry-After + 像素/解码上限）；④ 多上游加权转发与用途绑定短期转发票据；
⑤ OpenAPI→TS SDK 漂移门禁、Grafana 面板、Helm 交付与 Release 二进制/checksums。

### 改名、边界与邻近形态

- **HRPAuth → Armorial**（`5f91b80` 2026-12-20；tag `1.3.0` = `50589fd` 2026-11-24；AGPL-3.0；Go module 与 project id 仍为旧名）。
  `README.md:9` 原话：「…without acting as a Yggdrasil or skin service itself.」Yggdrasil 与皮肤管线 2026-10-06 已拆出（`knowledge/0001`）；
  `knowledge/0013` ADR 落地 **external-auth v1**：provider 微服务经 `PUT /services/external-auth/providers/:id` 注册（120s 租约），
  flow 带 `flow_id+challenge`（10 分钟），assertion 提交 `{challenge,result,receipt_sha256,subject}`，浏览器凭 `browser_proof+receipt` resume；
  关联前须主认证 ≤5 分钟 + 两步显式确认（展示账号邮箱、2 分钟 deadline）；按 provider 递增 `SessionGeneration` 事件撤销并写
  `external_auth_revocations`；限流 30/min/IP、10/min/provider+IP；OAuth2 authorization_code 强制 PKCE S256、refresh 轮换、client_credentials、
  resource/audience 绑定 service token。不是标准 OIDC 联邦。账号安全全部仍在：TOTP、WebAuthn、Email 2FA、恢复密钥、验证码。
- **vitra → KØRA**（`fd94adb` 2026-12-27；Tauri 2 启动器，**无 LICENSE**）：改名为 KØRA（`d8b3e25`，`/kora/updates/`）、6 套 Memories 解锁帽子/翅膀/光效
  （`9f457b4`，服务端只校验已解锁但信任启动器上报）、崩溃自动修复（`135279a`）、Friends（`5854610`）、徽章。
- **neoskin-dotnet**（`6fd2cbe` 2026-12-12；.NET 10 Native AOT 重写 blessing-skin-server 6.0.11_patch；**无 LICENSE**）：BS 重写阵营的 .NET 路线，品牌改 NeoSkin（`5252903`）、
  headless Chrome 软件 WebGL CI（`6fd2cbe`）、6 RID CI + tag 触发 Release。非启动器。
- **PigeonSkin-Server**（`6256b9b` 2026-12-16；Workers + D1 + R2 + Queues + DO；Apache-2.0 + NOTICE 分层）：新增搜索发现/IndexNow 队列
  （`docs/search-discovery.md`、`services/search-submissions.ts:146-162`）、私有纹理预览鉴权（`routes/protocol/protocol.ts:261-293`，`private, no-store`）、
  Live2D 动效、worker 分片 CI（`test-workers.mjs:29`）。
- **mythic-mirror**（`7cba020` 2026-11-22；Go 1.26/Fosite/ELv2）：离线/私有服 skin-station 后端，非启动器。3 提交：账号验证策略与 launcher 会话作用域收紧（`d46a0da`）；
  **签名 bug 修复**：`internal/keys/keys.go` 由 SHA256withRSA 改为协议要求的 SHA1withRSA（`crypto/sha1`、`crypto.SHA1`），匹配 authlib-injector 校验，测试同步。
- **valhalla**（`dcb0811` 2026-12-29；Python 3.15/Litestar/AGPL-3.0）：面向 HDSkins 模组的替代皮肤/元数据服务器，非竞品启动器、非 Yggdrasil；19 提交中无实质协议面变化。
- **Drasl**（`6557318` 2026-12-15）：本轮仅记录 HEAD，未逐文件重查；矩阵 Drasl 列沿用 2026-11-01 快照。
- **插件侧**：`blessing-skin-plugins`（`229f246` 2026-12-23）把 yggdrasil-connect 版本从 6.2.0 升到 6.2.1，与上游 fork `yggdrasil-connect`（`4238e49` 2026-12-24，6.1.0-0.4.0）同步了
  进服 scope 收紧（`PROFILE_SELECT && SERVER_JOIN`，`src/Models/AccessToken.php:113-114`）、改密吊销 Yggdrasil token（`src/Observers/UserObserver.php:12-20`）、单角色自动选择与按名选角（`AuthController.php:49-63`）、
  profile lookup 别名。
  `yggdrasil-connect` 另有 `e3a672a`（2026-12-24）：**SigV2** 入站签名替代 V1（见下）、UUID 归属校验、Twig XSS 修复（`views/blacklist.twig:78`、`views/servers.twig:28` 改 `textContent`）。
  注意：它是**第三方 Blessing Skin 站点的 Yggdrasil 服务端插件**（`README.md:1-3`），不是连接 SkinNexus 的客户端。

### 协议侧 delta（2026-12-31 取证）

- **authlib-injector 路由发现**（`79a08e6` 2026-12-26，PR #303 improved route discovery）：元数据新增可选 `serverRoutes` 映射；
  未提供时新客户端回退 `<ALI>/authserver`、`/sessionserver`、`/api`、`/minecraftservices`。SkinNexus 不发 `serverRoutes`，
  但 `X-Authlib-Injector-API-Location` 由 `server/internal/ygg/http.go:222` 下发 → 老客户端与新客户端回退路径都不变。
  可选升级项：补 `serverRoutes` 与 `minecraftservices/player/certificates`（后者是正版证书面，不在当前契约内）。
- **yggdrasil-connect SigV2**（`e3a672a`，`src/Middleware/UnionHostVerify.php:51-103`、`verifyV2`）：入站验签**只认** `X-Message-Signature-V2`，且要求
  `X-Union-Audience` 必须等于本站后端代码；签名载荷为
  `json_encode(['bs-union-host-request-v2', strtoupper($request->getMethod()), $request->getRequestUri(), $audience, (string)$request->header('Content-Type',''), (string)$timestamp, $nonce, hash('sha256', $request->getContent())], JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE)`，
  RSA-SHA256；nonce 用 `Cache::add(..., 60)` 原子防并发重放。时间戳窗口 `-10s..+30s`。
  SkinNexus 的 `internal/union` 入站验签仍是 V1 三头（`X-Message-Signature` 对 `rawBody+timestamp+nonce` 的 RSA-SHA256）。
  **若 MUA hub 同步切到 V2，本站入站验签会 403**；升级方向：补 V2 验签（含 method/URI/audience/Content-Type/body 哈希的规范化）与 `X-Union-Audience` 配置项，保留 V1 兼容窗口。
- **纹理签名算法**：mythic-mirror `7cba020` 把 property 签名从 SHA256withRSA 改回 SHA1withRSA；SkinNexus `server/internal/ygg/signer.go:112-113` 已是 SHA1 PKCS#1 v1.5，与之对齐。

## 可借鉴的工程纪律

1. **闭环后再宣传**：element-skin「材质文件 LRU 缓存」README 有、源码无；但其 90% 覆盖率闸是真的。
2. **错误契约不带文案**：`{object, operation, reason, params}` 把失败分类与人话彻底分开。
3. **公共配置白名单并校验数量**：多一个键就报错（`publicsite/public.go:64-69`）。
4. **迁移前自动备份**：Drasl 默认开；我方 SQLite 已自动（`internal/backup` + `migrate_boot.go:33`，保留 3 份，失败拒迁）+ `backup` CLI；MySQL/PG 仍靠手工（`deploy.md` §2.6）。
5. **未实现就 501**：声明面与实现面分离，不伪装成功。
6. **多前缀挂一个 handler**：协议方言差异集中在挂载层。
7. **Webhook 投递器**（element-skin）：两阶段 DB claim + lease、退避、死信、SSRF 防护 DialContext、
   投递前权限复核——我方 `internal/jobs` 已有 lease/退避与死信管理（failed 可删、批量重试、管理 UI），差距在投递前权限复核与 SSRF 出站约束。
8. **不留长期兼容分支**：两家 Go 竞品都无 v1/v2 双写包袱。
9. **发布工程成套**（AsterYggdrasil）：6 目标 Release 二进制 + checksums + cosign + 多架构镜像 + Helm；是我方「长期发布工程」缺口的现成样板。
10. **OpenAPI→SDK 漂移门禁**（AsterYggdrasil）：CI 重新生成 SDK 并校验无 diff；可替代手工维护 openapi 的漂移风险。

## 各家安全与正确性反面教材

仅作技术对照，不作宣传素材。

- **vSkin**：限流与 OAuth state 都存进程内存（重启即失效）；材质头基址与实际挂载点不一致；
  删除没删到行也返回 ok（`site_routes.py:209-215`）。
- **element-skin**：`DeleteFile` 全路径零调用，行删了文件永留盘上；`RecountUsage` 无生产调用方。
- **blessing**：举报处置 delete 跳过引用计数守卫（`ReportController.php:112-113`），共享内容连坐；
  验证链接永不过期；列表排序列名来自请求直进 `orderBy`。
- **Drasl**：`/web/texture/resolved/{token}` 的 AEAD token 无时间戳（`common.go:52-73`），
  「防缓存」URL 实际永久有效；`services.go:69` cape 仍是 TODO。
- **mythic-mirror**：纹理 property 一度用 SHA256withRSA 签名，与 authlib-injector 的 SHA1 校验不符，`7cba020` 修复——协议算法细节要按客户端校验实现为准。
- **KØRA（原 vitra）**：Memories 解锁物项服务端只校验「已解锁」却信任启动器上报，客户端可伪造。
