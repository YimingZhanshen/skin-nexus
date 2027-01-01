<div align="center">

# SkinNexus / 肤枢

[English](README.md)

<img src="docs/assets/logo.svg" width="140" alt="SkinNexus 像素枢纽 N 标识">

> 自托管的 Minecraft（我的世界）皮肤站、Yggdrasil 外置登录与玩家管理服务：玩家在启动器登录一次就能直接进服，皮肤与披风随登录生效，身份、皮肤与管理都握在你自己手里。

[![CI](https://github.com/YimingZhanshen/skin-nexus/actions/workflows/ci.yml/badge.svg)](https://github.com/YimingZhanshen/skin-nexus/actions/workflows/ci.yml) [![release v0.7.0](https://img.shields.io/badge/release-v0.7.0-blue)](https://github.com/YimingZhanshen/skin-nexus/releases/tag/v0.7.0) [![license AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-green)](LICENSE)

[它是什么](#它是什么) · [为什么选 SkinNexus](#为什么选-skinnexus) · [快速开始](#快速开始) · [功能](#功能) · [文档站](https://docs.skin.yimingzhanshen.cn/) · [许可](#贡献与许可)

</div>

---

<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/hero-join-flow.png">
    <img src="docs/assets/hero-join-flow.gif" width="1000" alt="动画：启动器界面显示账号已登录，点击进服后直接进入服务器，全程不输密码">
  </picture>
</p>

## 它是什么

离线模式的社区服有一个身份问题：服务器认不出谁是谁。常见的绕法是 AuthMe 这类游戏内密码锁，玩家每次进服都得敲一遍 `/login <密码>`，皮肤则另靠 Mod 解决。皮肤站解决了其中一部分，但裸的 blessing-skin-server（bs）只托管皮肤：通过 Yggdrasil 的启动器登录，或通过 OIDC 的设备码登录，都要靠插件拼起来。

SkinNexus 是一个自托管皮肤站，把缺的那一半内置了进来：兼容 Yggdrasil 的外置登录端点（authlib-injector 契约）、可选的 OIDC 设备码登录、面向玩家的皮肤/披风/衣柜站点，以及管理玩家、封禁与内容的管理面板。玩家在兼容启动器里登录一次即可进服，不用重新输入密码；皮肤与披风随登录加载。**面向谁：** 离线模式的社区服服主与皮肤站管理员，尤其是正在用 bs 加 Yggdrasil 插件的人、准备从 blessing-skin-server 迁出的团队、想以低成本部署（Docker Compose 或 SQLite）的小服；其次是启动器、插件与主题作者。一个 Go 二进制加一个 Vue 3 前端，AGPL-3.0，当前发布 v0.7.0。

## 为什么选 SkinNexus

如今不少社区服把 bs 与 Yggdrasil/OIDC 插件或游戏侧密码锁一起用。SkinNexus 从这套组合出发，把它收拢成一个系统：一套数据模型，一条升级路径。

| 领域 | blessing-skin-server（bs）常见部署形态 | SkinNexus |
|---|---|---|
| 外置登录（免密） | 皮肤站本身只托管皮肤，Yggdrasil 或 OIDC 登录要靠另行安装的插件 | Yggdrasil 端点内置（authlib-injector 契约）；OIDC 设备码登录内置，一项设置即可开启 |
| 从 bs 无损迁入 | — | `migrate preflight → dry-run → import` 保留账号、角色、UUID、旧密码哈希与纹理文件；老站只读，回滚就是恢复目标备份（步骤见下文「最小示例」） |
| 账号级封禁 | 站内封禁；要在进服时拒绝玩家，得靠 Yggdrasil 插件或游戏侧密码锁 | 封禁账号会吊销站内会话、启动器令牌、OIDC 令牌与进服会话，Yggdrasil 的登录与进服路径同样拒绝；改角色名不改 UUID，所以不会解除封禁 |
| 违规材质处置 | 举报处置会跳过引用计数守卫，也不留墓碑（快照 2026-11-01） | 先清点引用（玩家、衣柜、头像）；仍被引用的材质改为隐藏而不删除，删除会留下墓碑 |
| 搜索可见性 | 内容页多为 Twig 壳，服务端渲染有限（快照 2026-11-01） | 服务端渲染的首页与材质详情页、sitemap、robots.txt、llms.txt，以及可选的 IndexNow 提交（默认关闭，带重试账本） |
| 部署与运维 | PHP/Laravel + MySQL 栈，部署与升级都要维护运行环境 | Go 单二进制 + Vue 3；MySQL、MariaDB、PostgreSQL 或 SQLite；官方 GHCR 镜像与一份 Compose 文件；面板内置部署自检；统一的运维 CLI |
| 扩展生态 | 插件生态庞大，但插件目录没有签名链（快照 2026-11-01） | Ed25519 签名的插件市场与主题市场；免构建主题包；带 guard 与持久任务队列的插件宿主 |

这个领域里的其他项目各有取舍：Drasl（Go）工程纪律扎实，挂载了 authlib-injector 之外的完整接口面，包括 `/publickeys` 与证书族；Armorial（原 HRPAuth）的 MFA 栈最深（TOTP / WebAuthn / 邮箱二要素 / 恢复密钥），但 Yggdrasil 与皮肤站已拆出本仓；新入场的 AsterYggdrasil（Rust）在对象存储、全文检索与发布工程上成体系；chrly 专注 Ely.by 生态的签名纹理分发；element-skin 功能面较广；PigeonSkin 以 Cloudflare 免费服务方案占位搜索。表中的 bs 一列依据 [docs/competitor-analysis.md](docs/competitor-analysis.md)：逐格都有源码出处——bs 列事实取自 2026-11-01 快照（复测 2026-11-09，状态校正与增补 2026-11-15），竞品列与 SkinNexus 列为 2026-12-31 快照（AsterYggdrasil `0ce44d3d`、Armorial `5f91b80`、Drasl `6557318` 等）；竞品仍在演进，证据与方法见[竞品分析](https://docs.skin.yimingzhanshen.cn/competitor-analysis)。

同样的纪律也体现在仓库本身：CI 里跑六套真实数据库的集成测试（MySQL 8.0/5.7、MariaDB 11.4/10.11、PostgreSQL 16、SQLite）；一道 AST 闸把错误码收口在闭集目录里；`scripts/check-docs.mjs` 对照代码校验文档里的环境变量与快速开始键。在一台 2 核 / 3.5GB 的 VPS 上，记录到的一次运行里，落地页约 600 RPS、纹理分发 5,182 RPS、Yggdrasil 元数据 2,365 RPS，全程零错误；这是小机器上的实测，不是容量承诺（见 [docs/CHANGELOG.md](docs/CHANGELOG.md)）。想先看它跑起来？[快速开始](#快速开始) 只起一个新站，不会碰现有的 bs；搬数据是之后独立的一步，对老站只读。

## 功能

- **玩家**：拖拽上传皮肤与披风并带 3D 预览、组建衣柜、浏览皮肤库、举报与收藏；TOTP 两步验证与恢复码、通行密钥（WebAuthn；需在面板开启，且站点为 HTTPS 或 localhost）、登录设备列表、邮箱验证、找回密码，以及公开表单上可选的验证码。网页界面提供英文与简体中文。
- **站长与管理员**：管理玩家与内容；账号级封禁会吊销会话与启动器令牌；邀请码、公告、操作/审计记录，以及主题包与主题切换；带引用计数与墓碑的材质处置；面板部署自检（站点、迁移、邮件与 DNS、验证闸、预览渲染、静态资源、签名密钥环）；可下载的脱敏诊断包；一致的 SQLite 快照与备份。
- **游戏服与启动器**：内置 Yggdrasil 端点，`/api/yggdrasil/**` 旧线协议与现有启动器保持兼容；可选的 OIDC 设备码登录；正版档案的 Mojang sessionserver 兜底（默认开）；MUA Union 互通；可选的按服接入模块；官方启动器 API 插件。
- **扩展与可发现性**：Ed25519 签名的插件市场（goja 宿主、guards、持久任务）与主题市场；免构建主题包；服务端渲染的首页与详情页，配合 sitemap、robots.txt 与 llms.txt；启用后按事件提交 IndexNow，并带重试账本。
- **运维**：同一个二进制也是运维 CLI（`doctor`、`fsck`、`maintenance`、`backup`、`set-password`、`disable-2fa`、`disable-captcha`、`clear-custom-code`、`redetect-models`、`verify-proxy`、`migrate`、`version`）；argon2id 密码哈希，兼容 12 条旧 bs/AuthMe 算式并惰性重哈希；会话与启动器令牌只存 SHA-256 摘要；可选的 Prometheus `/metrics` 端点（默认关闭）。

<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-diag-check.png">
    <img src="docs/assets/card-diag-check.gif" width="286" alt="动画：管理面板重新执行部署自检，各项依次落为正常、需注意、有问题徽标，并从失败项发出测试邮件">
  </picture>
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-refcount-block.png">
    <img src="docs/assets/card-refcount-block.gif" width="286" alt="动画：删除被举报的材质被拒绝，因为仍有角色、衣柜和头像引用它；管理员改为下架，处置证据保留">
  </picture>
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-upload-skin.png">
    <img src="docs/assets/card-upload-skin.gif" width="286" alt="动画：把 PNG 拖进上传区，本地预览与上传进度出现，文件随即落到材质列表首行">
  </picture>
</p>

完整功能导览：[文档站](https://docs.skin.yimingzhanshen.cn/)。技术底座：一个 Go 二进制 + Vue 3，数据库可选 MySQL / MariaDB / PostgreSQL / SQLite。

### V4 界面与交互

- **四种天色与零抖动导航**：内置晴日、傍晚、雨天、晴夜四种天色与圆角玻璃风格，首帧前定型，服务端页面与 SPA 共用令牌与顶栏；固定顶栏与后台标题标签在 360–1920px 间切换位移 0px，手机端（≤760px）底部提供五格常用快捷栏。
- **更衣间与衣柜**：`/user/dashboard` 采用左 3D 角色、右衣柜布局，点选皮肤或披风即穿并保存；保存失败自动回滚并提示原因，成功后支持一键「换回来」撤回。衣柜使用静态缩略图网格，单角色自动免选人；上传在 `/user/upload`，启动器接入在 `/user/access`。
- **皮肤库、双栏详情页与外层缩略图**：皮肤库去掉冗余外框、提高陈列密度，披风缩略图只裁朝外一面；详情页改为双栏，左侧 3D 舞台支持切动作、开关外层、自转和试穿站内公开披风，离屏暂停绘制并在 WebGL 丢失时自动恢复。服务端缩略图已补画衣服、袖子与裤腿外层（64×32 旧皮不变，`RenderVersion` 为 6）。
- **场景合影（`/photo`，默认关闭）**：最多邀请三名角色或皮肤同框并导出 PNG，支持移走与撤回，按站位数自动取景补边。由后台设置 `group_photo_enabled` / `group_photo_scenes` 或主题包 `photo_scenes` 控制；仓库自带不改配色的校园场景主题包 [`examples/themes/wzbc-campus/`](examples/themes/wzbc-campus/)，主程序本身不含校园素材。
- **插件 iframe 天色实时跟随**：切换天色时宿主通过 `postMessage` 推送带 `sky` 字段的 `theme` 消息，插件页实时换色而不重载（示例见 [`examples/plugins/hello-ui/`](examples/plugins/hello-ui/)）。

#### 场景合影与四种天色预览

以下机位来自可选主题包 [`examples/themes/wzbc-campus/`](examples/themes/wzbc-campus/)（`/photo` 默认关闭；启用后另带首页背景与顶栏标志，不改动站点配色，四种天色照常切换）。

<table>
  <tr><th width="50%">晴日</th><th width="50%">傍晚</th></tr>
  <tr>
    <td><img src="examples/themes/wzbc-campus/field-day.webp" alt="南校区操场晴日场景"></td>
    <td><img src="examples/themes/wzbc-campus/field-dusk.webp" alt="南校区操场傍晚场景"></td>
  </tr>
  <tr><th>晴夜</th><th>雨天</th></tr>
  <tr>
    <td><img src="examples/themes/wzbc-campus/field-night.webp" alt="南校区操场晴夜场景"></td>
    <td><img src="examples/themes/wzbc-campus/field-rain.webp" alt="南校区操场雨天场景"></td>
  </tr>
</table>
## 快速开始

需要 Docker Engine 与 Compose v2 插件（快速开始文件用到了 `pull_policy`）、用于生成密钥的 `openssl`，以及一个浏览器。镜像发布在 GHCR：`ghcr.io/yimingzhanshen/skin-nexus:latest`（公开，无需 `docker login`）；不用克隆源码，下面的命令只下载 Compose 文件并写入 `.env`，也不会触碰现有的 blessing-skin-server。

```bash
mkdir skin-nexus && cd skin-nexus
curl -fsSLO https://raw.githubusercontent.com/YimingZhanshen/skin-nexus/main/docker-compose.quickstart.yml
cat > .env <<EOF
SKIN_BASE_URL=https://skin.example.com
SKIN_DB_PASSWORD=$(openssl rand -hex 16)
SKIN_DB_ROOT_PASSWORD=$(openssl rand -hex 16)
SKIN_ADMIN_TOKEN=$(openssl rand -hex 32)
SKIN_SETUP_TOKEN=$(openssl rand -hex 16)
EOF
docker compose -f docker-compose.quickstart.yml up -d
```

打开 `http://<主机>:8080/setup`。在空数据库上，第一次打开安装向导会创建超级管理员并关闭安装入口；由于表单在任何人存在之前就能访问，它会要求上面设置的 `SKIN_SETUP_TOKEN`。填入站点名、管理员账号（昵称、邮箱、密码）、皮肤域名与安装令牌。向导是单向门：完成后安装端点永远返回 404。如果把 `SKIN_SETUP_TOKEN` 留空，站点尚未初始化期间每次启动都会随机生成一个令牌并打在启动日志里；令牌错误返回 HTTP 403。

升级时保留数据卷（`skin-data`、`skin-db`），只替换容器：

```bash
docker compose -f docker-compose.quickstart.yml pull && docker compose -f docker-compose.quickstart.yml up -d
```

数据库 schema 迁移只前进、不回滚，因此回滚的做法是用先前的镜像 tag（`SKIN_IMAGE_TAG`）配合事先做好的备份运行。升级前先读[部署文档](https://docs.skin.yimingzhanshen.cn/deploy)。

上线前两件事：

1. **反向代理**：转发 `X-Forwarded-Proto` 与 `X-Forwarded-For`（Nginx 配置照抄[部署文档](https://docs.skin.yimingzhanshen.cn/deploy)）。缺了它们，协议识别、按 IP 的注册限制与登录限流看到的都是代理地址而不是玩家地址。`SKIN_TRUSTED_PROXIES` 控制哪些对端可以声称 `X-Forwarded-For`（留空表示信任 loopback 与私有网段）。不要把 8080 端口直接暴露到公网。
2. **备份签名密钥**：把 `/data/sign-key.pem` 从 `skin-data` 卷里拷出来（启用 OIDC 时还有 `oidc-key.pem`）。它在首次启动时生成；丢了它，玩家已下载的皮肤档案都会验签失败。整卷备份命令见部署文档。

更多选项，包括外部数据库（MySQL 5.7/8.0、MariaDB 10.11/11.4、PostgreSQL 14+、SQLite）、裸机 / systemd、反向代理、备份与排错，都在 [docs.skin.yimingzhanshen.cn/deploy](https://docs.skin.yimingzhanshen.cn/deploy)。从 blessing-skin-server 过来？先看[迁移指南](https://docs.skin.yimingzhanshen.cn/migration)：先检查、再预演、后切换，并带回滚路径。

## 最小示例：从 blessing-skin-server 迁移

迁移是在新站跑起来之后的独立一步，由运维者驱动：先检查，再预演，后导入。`migrate preflight` 只读，不连接任何数据库；`migrate import --dry-run` 不写入任何东西；正式导入会查询老库并读取、复制老纹理树，老站保持不动。仓库在 [`demo/legacy`](demo/README.md) 下带了一份完全虚构的夹具（3 个用户、3 个角色、4 个材质、4 条 UUID 映射、2 个邀请码；密码为 `demo1234`），让你在碰真实数据之前就能跑完整套流程：

```bash
cd server

# 1. 预检：只读检查老站 .env 的密码算式与纹理树
go run ./cmd/skin-nexus migrate preflight \
  --env ../demo/legacy/.env --textures ../demo/legacy/textures

# 2. 试跑：读取老站夹具并报告将要导入什么；不写入任何东西
go run ./cmd/skin-nexus migrate import \
  --source-dsn sqlite:$(pwd)/../demo/legacy/legacy.db \
  --target-dsn sqlite:/path/to/skin-nexus.db \
  --source-prefix legacy_ \
  --textures-src ../demo/legacy/textures \
  --textures-dst /path/to/skin-nexus-textures \
  --dry-run

# 3. 正式导入：去掉 --dry-run 跑同一条命令
#    （先备份目标数据库与纹理目录）
```

上面的目标路径是占位符；目标站必须先以 `SKIN_AUTO_MIGRATE=true` 启动过一次，让 schema 建好。在夹具上，实测结果（2026-11-15，两端均为 SQLite，来自 [`demo/README.md`](demo/README.md)）是：

- 预检报告纹理树 4/4 全部通过（`hashMismatch=0`、`badIHDR=0`），bcrypt 链对齐；
- 试跑报告 users 3 / players 3 / textures 4 / uuid_map 4 / options 2 / closet 3 / 邀请码 2；
- 正式导入每行都插入、零跳过，并打印 `uuid clean: in=4 orphans=1 out=3`；孤立的 `GhostDemo` 映射被 UUID 清洗器丢弃；
- 导入后，用 `SKIN_LEGACY_ENV` 指向夹具 `.env` 启动服务，`alice@example.com`（超管）、`bob@example.com`、`carol@example.com` 都能用 `demo1234` 登录；旧密码哈希无需重置即可继续验证（网页登录时惰性重哈希为 argon2id）。实测的 Yggdrasil `authenticate` 调用中，alice 的旧密码返回 HTTP 200，profile 为 `AliceDemo`，UUID `aaaa1111…` 保持不变。

真实数据请按 [`docs/migration.md`](docs/migration.md) 的完整手册执行：分叉 bs schema 的变体预检、目标备份、针对非 bcrypt/argon2 哈希站点的 `SKIN_LEGACY_ENV`、对账断言与回滚。文件名不是内容哈希（`HASH-MISMATCH`）的文件会被拒绝，而不是悄悄复制；预检会在你正式导入前列出它们。Docker 部署在容器内运行同样的命令，例如 `docker compose exec skin-nexus /app/skin-nexus migrate preflight …`，路径换成容器内路径。

## 校外邀请码申请

社团官网或可信转发服务可将校外申请提交到皮肤站，无需 SMTP 发信或验邮，完整契约见 [`docs/invite-applications.md`](docs/invite-applications.md)：

- **提交与查询隔离**：内部服务通过 HMAC-SHA256 签名调用 `POST /internal/v1/invite-applications` 提交申请；申请人凭浏览器本地生成的随机令牌通过 `POST /api/v1/invite-applications/receipt` 查询进度与结果（等候 7 天，决定后保留 48 小时，注册核销即停止展示）。
- **密钥配置与反代限制**：配置 `SKIN_INVITE_KEY_ID`（1–32 位小写字母、数字或短横线）与 `SKIN_INVITE_SECRET`（独立 32 字节小写 hex 密钥，禁止复用 `SKIN_ADMIN_TOKEN`）；**公网反向代理必须拦掉 `/internal/`**。
- **站内通知与同事务审计**：新申请会向全部管理员发送站内通知，管理员在「管理 → 校外申请」审核。通过或拒绝与审计日志在同一事务落库（`invite_application_approve` / `invite_application_reject`），拒绝理由记入审计，称呼、邮箱与邀请码不进审计。
- **数据库迁移**：三套 DDL 树已同步新增 `0041_invite_applications.sql`（MySQL / MariaDB / PostgreSQL / SQLite）。
## 配置

快速开始的 Compose 文件只设置了必需项，其余都有默认值。下面 5 个是它的 `.env` 文件携带的变量，另加 3 个最常用的可选项：

| 变量 | 快速开始中的必填/默认 | 用途 |
|---|---|---|
| `SKIN_BASE_URL` | 必填（如 `https://skin.example.com`） | 站点公开地址，用于纹理 URL、页面链接与默认 OIDC issuer。首次启动前定成最终地址：之后再改，新旧纹理 URL 会同时存在。 |
| `SKIN_DB_PASSWORD` | 必填 | 内置 MySQL `skin` 用户的密码；同时代入 `SKIN_DATABASE_DSN` 与 `MYSQL_PASSWORD`。 |
| `SKIN_DB_ROOT_PASSWORD` | 必填 | 仅用于随附的 `mysql:8.0` 服务的 root 密码。 |
| `SKIN_ADMIN_TOKEN` | 快速开始 Compose 文件要求必填 | 管理端点的机器/API 回退（`X-Admin-Token`）。面板本身用管理员账号登录；自行维护的部署里留空即关闭机器令牌通道。 |
| `SKIN_SETUP_TOKEN` | 可选；留空则每次启动随机生成并打印到日志 | 安装向导索取的一次性令牌。它关上「空站第一个访客成为超管」的窗口；令牌错误返回 HTTP 403；站点初始化后忽略。 |
| `SKIN_DATA_DIR` | 快速开始 Compose 中固定为 `/data`（源码默认 `./data`） | 数据根目录：`textures/`、`themes/`、签名密钥、`logs/`、`backups/`。 |
| `SKIN_MOJANG_FALLBACK` | `1`（开启） | `profile`/`hasJoined` 本地未命中时查询 Mojang 官方 sessionserver。设 `0` 可避免出站请求；面板开关 `ygg_mojang_fallback` 在运行时覆盖它。 |
| `SKIN_PORT` | `8080`（仅 Compose 读取） | 映射到容器 8080 的宿主端口。 |

站点跑起来之后，面板承载的设置（站点名、皮肤域名、SMTP、限流、联邦参数）都存在数据库里，应改到管理面板；对应的环境变量只是首次启动的默认值。另外记住，`.env` 只为 Compose 文件做插值：没有写进 Compose 文件 `environment:` 的变量不会进入容器。

完整环境变量表、数据库选项、反向代理设置与备份流程：[docs.skin.yimingzhanshen.cn/deploy](https://docs.skin.yimingzhanshen.cn/deploy)（仓库副本：[`docs/deploy.md`](docs/deploy.md)）。

## 边界与限制

- **不做对象存储与 CDN 集成。** 纹理由 `SKIN_DATA_DIR`（镜像内 `/data`）下的本地磁盘保存；没有 S3/OSS/COS 适配器，也没有 CDN 缓存刷新 API；面板的 CDN 开关只改变 CDN 后客户端 IP 的识别方式。请把 `skin-data` 卷与数据库一起备份。
- **没有 `/publickeys` 端点与证书族。** Yggdrasil 元数据按 authlib-injector 惯例公布纹理签名公钥，OIDC discovery 位于 `/api/yggdrasil/.well-known/openid-configuration`；`minecraftservices/publickeys` 返回 404，与 bs 一致。外置登录面向 authlib-injector 兼容启动器（以及 OIDC 设备码启动器），而不是指向 `-Dminecraft.api.*.host` 的原生客户端。
- **不做 Microsoft/Xbox Live 登录，也没有内置的正版账号绑定。** 账号即站点账号。正版玩家由 Mojang sessionserver 兜底覆盖（`SKIN_MOJANG_FALLBACK`，默认开，本地未命中会发往 Mojang）；没有把 Mojang 账号绑定到站点账号的内置代码路径。
- **可选模块默认关闭，需要显式开启。** OIDC 设备码登录（`SKIN_OIDC_ENABLED`）、MUA Union、按服接入模块、IndexNow、验证码、通行密钥、`/metrics` 以及第三方登录提供方，各自都需要一步开启。开启 IndexNow 会把公开站点 URL 提交给微软 Bing。
- **升级只前进 schema。** 应用不会回滚迁移；回滚意味着用之前的镜像 tag（`SKIN_IMAGE_TAG`）配合事先做的备份运行。把会话与启动器令牌改存 SHA-256 摘要的那个版本（0.6.x）是单向的：之后降级会迫使玩家与启动器重新登录。每次升级前请备份数据库与 `skin-data`。
- **CI 覆盖什么、不覆盖什么。** CI 运行单元测试、race 测试、基于一次性 SQLite 文件的环回 Server Access E2E、前端测试/构建/审计，以及 MySQL 8.0/5.7、MariaDB 11.4/10.11、PostgreSQL 16 与 SQLite 上的集成测试套件。它不启动真实 Minecraft 客户端、authlib-injector 或浏览器；Server Access E2E 不能替代真实客户端与外部数据库上的验收（见 [`docs/compat-matrix.md`](docs/compat-matrix.md)）。
- **文档以中文为主。** 文档站、部署与迁移手册以及知识手册都用中文写成。两份 README 与网页界面（英文 / 简体中文）是双语的，但 README 之外的英文覆盖较薄。

## 项目结构与开发

```
server/        Go 后端：cmd/skin-nexus（HTTP 服务 + 运维 CLI）、cmd/skin-plugin（打包/签名 CLI）、
               internal/（ygg、oidc、auth、texture、migrate、store、webapi、adminapi、plugin、seo 等）
  migrations/  mysql/、sqlite/、postgres/ 三套 DDL 树
web/           Vue 3 + Vite 前端（npm ci && npm run build → web/dist）
docs/          VitePress 文档站与仓库内手册
demo/          虚构的 blessing-skin-server 夹具，用于迁移演练
scripts/       仓库闸门（check-docs、check-locales 等）
docker-compose.quickstart.yml, docker-compose.yml, Dockerfile
```

工具链：Go 1.26.0（`server/go.mod`），文档站用 Node 22.x（`docs/package.json` 的 `engines`；CI 中 web 与 docs 都用 Node 22），镜像由 Docker 构建。最短的本地循环：

```bash
# 后端：构建、vet、测试
cd server && go build ./... && go vet ./... && go test ./...

# 后端集成测试（需要可达的测试库）
SKIN_TEST_DSN='user:pass@tcp(127.0.0.1:3306)/skin_nexus_test?parseTime=true' \
  go test -tags integration ./internal/store/

# 前端
cd web && npm ci && npm run build

# 文档站
cd docs && npm ci && npm run docs:build
```

CI（`.github/workflows/ci.yml`）还包含 race 测试、六套数据库的组合矩阵、Server Access E2E、多语言与错误码一致性检查、文档作业以及 Docker 构建检查。构建、CI 与自检细节见 [`docs/build.md`](docs/build.md)。

## 文档

| 我想…… | 去这里 |
|---|---|
| 部署、环境变量、反向代理、备份 | [docs.skin.yimingzhanshen.cn/deploy](https://docs.skin.yimingzhanshen.cn/deploy) |
| 从 blessing-skin-server 迁移 | [docs.skin.yimingzhanshen.cn/migration](https://docs.skin.yimingzhanshen.cn/migration) · [`docs/migration.md`](docs/migration.md) |
| 校外邀请码申请接口与私链契约 | [`docs/invite-applications.md`](docs/invite-applications.md) |
| 从源码构建、理解 CI | [docs.skin.yimingzhanshen.cn/build](https://docs.skin.yimingzhanshen.cn/build) |
| 查协议兼容情况 | [docs.skin.yimingzhanshen.cn/compat-matrix](https://docs.skin.yimingzhanshen.cn/compat-matrix) |
| 写插件或主题，或配置场景合影 | [plugin-spec](https://docs.skin.yimingzhanshen.cn/plugin-spec) · [theme-spec](https://docs.skin.yimingzhanshen.cn/theme-spec) · [`docs/theme-spec.md`](docs/theme-spec.md) |
| 发布与签名扩展 | [docs.skin.yimingzhanshen.cn/plugin-publishing](https://docs.skin.yimingzhanshen.cn/plugin-publishing) |
| 对接启动器 | [docs.skin.yimingzhanshen.cn/launcher-api](https://docs.skin.yimingzhanshen.cn/launcher-api) |
| 使用可选的按服接入模块 | [`docs/server-access.md`](docs/server-access.md) |
| 读竞品证据与方法 | [docs.skin.yimingzhanshen.cn/competitor-analysis](https://docs.skin.yimingzhanshen.cn/competitor-analysis) |
| 看改了什么、何时改的 | [`docs/CHANGELOG.md`](docs/CHANGELOG.md) |
| 翻知识手册 | [docs.skin.yimingzhanshen.cn/handbook](https://docs.skin.yimingzhanshen.cn/handbook/) |

当前版本：v0.7.0。最近一次变更（2027-01-02）：合并 V4 界面改版（四种天色、零抖动导航、更衣间、皮肤库、场景合影、插件天色跟随）与校外邀请码申请；完整历史见 [docs/CHANGELOG.md](docs/CHANGELOG.md)。

## 贡献与许可

SkinNexus 以 AGPL-3.0 许可发布，见 [`LICENSE`](LICENSE)。`Copyright (c) 2026 YMZS (YimingZhanshen) and SkinNexus contributors`。

欢迎贡献：翻译（界面为英文 / 简体中文）、主题包、插件、代码与文档。提 issue 或 pull request 即可；分支模型、提交格式与 PR 要求见 [`CONTRIBUTING.md`](CONTRIBUTING.md)。治理模式为 BDFL，变更走 pull request，见 [`GOVERNANCE.md`](GOVERNANCE.md)；参与行为规范见 [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md)，漏洞报告与支持版本见 [`SECURITY.md`](SECURITY.md)。
