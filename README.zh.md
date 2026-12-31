<p align="center">
  <a href="README.md">English</a>
</p>

<p align="center">
  <img src="docs/assets/logo.svg" alt="SkinNexus" width="96" height="96">
</p>

<h1 align="center">SkinNexus / 肤枢</h1>

<p align="center">温州商学院 Minecraft 社团（WZBC MC）皮肤站与自托管外置登录服务：启动器登录一次直接进服，皮肤、披风与角色管理都握在自己手里。</p>

<p align="center">
  <a href="https://github.com/YimingZhanshen/skin-nexus/releases/tag/v0.7.0"><img src="https://img.shields.io/badge/release-v0.7.0-601986" alt="release v0.7.0"></a>
  <a href="https://github.com/WZBCMC/skin-nexus/actions/workflows/ci.yml"><img src="https://github.com/WZBCMC/skin-nexus/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8" alt="Go 1.26">
  <img src="https://img.shields.io/badge/Vue-3-42B883" alt="Vue 3">
  <img src="https://img.shields.io/badge/Node.js-22-43853D" alt="Node.js 22">
  <img src="https://img.shields.io/badge/DB-MySQL%20%7C%20MariaDB%20%7C%20PostgreSQL%20%7C%20SQLite-24292F" alt="Supported databases">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-287A50" alt="AGPL-3.0"></a>
</p>

<p align="center">
  <a href="#功能亮点">功能亮点</a> ·
  <a href="#界面与场景">界面与场景</a> ·
  <a href="#快速部署">快速部署</a> ·
  <a href="#校外邀请码申请">校外邀请码申请</a> ·
  <a href="#架构与开发">架构与开发</a> ·
  <a href="#文档索引">文档索引</a> ·
  <a href="#边界与许可">边界与许可</a>
</p>

本仓库（[WZBCMC/skin-nexus](https://github.com/WZBCMC/skin-nexus)）直接服务于 WZBC MC 社团皮肤站，也适用于离线模式社区服自托管。项目基于上游 [SkinNexus](https://github.com/YimingZhanshen/skin-nexus)，采用单 Go 二进制 + Vue 3 前端，内置 Yggdrasil 外置登录（兼容 authlib-injector 契约）、可选 OIDC 设备码登录、皮肤与披风管理、衣柜换装与站长治理后台。

## 功能亮点

### V4 界面与交互

- **四种天色与零抖动导航**：内置晴日、傍晚、雨天、晴夜四种天色与圆角玻璃风格，首帧前定型，服务端页面与 SPA 共用令牌与顶栏；固定顶栏与后台标题标签在 360–1920px 间切换位移 0px，手机端（≤760px）底部提供五格常用快捷栏。
- **更衣间与衣柜**：`/user/dashboard` 采用左 3D 角色、右衣柜布局，点选皮肤或披风即穿并保存；保存失败自动回滚并提示原因，成功后支持一键「换回来」撤回。衣柜使用静态缩略图网格，单角色自动免选人；上传在 `/user/upload`，启动器接入在 `/user/access`。
- **皮肤库、双栏详情页与外层缩略图**：皮肤库去掉冗余外框、提高陈列密度，披风缩略图只裁朝外一面；详情页改为双栏，左侧 3D 舞台支持切动作、开关外层、自转和试穿站内公开披风，离屏暂停绘制并在 WebGL 丢失时自动恢复。服务端缩略图已补画衣服、袖子与裤腿外层（64×32 旧皮不变，`RenderVersion` 为 6）。
- **场景合影（`/photo`，默认关闭）**：最多邀请三名角色或皮肤同框并导出 PNG，支持移走与撤回，按站位数自动取景补边。由后台设置 `group_photo_enabled` / `group_photo_scenes` 或主题包 `photo_scenes` 控制；仓库自带不改配色的校园场景主题包 [`examples/themes/wzbc-campus/`](examples/themes/wzbc-campus/)，主程序本身不含校园素材。
- **插件 iframe 天色实时跟随**：切换天色时宿主通过 `postMessage` 推送带 `sky` 字段的 `theme` 消息，插件页实时换色而不重载（示例见 [`examples/plugins/hello-ui/`](examples/plugins/hello-ui/)）。

### 外置登录、安全与站长运维

- **外置登录与账号安全**：内置 `/api/yggdrasil` 端点、可选 OIDC 设备码登录、正版档案 Mojang sessionserver 兜底（默认开）、MUA Union 互通与可选按服接入模块；支持 TOTP 两步验证与备用码、通行密钥（WebAuthn，默认关）、登录设备管理、邮箱验证、找回密码与可选人机验证。账号级封禁同步吊销站内会话、启动器令牌与 OIDC 令牌，改角色名不改 UUID。
- **站长治理与迁移**：违规皮肤删除前先清点角色、衣柜与头像引用，仍被引用时改为下架隐藏并留证；管理面板内置部署自检、审计日志、脱敏诊断包与 SQLite 快照备份。同一二进制即运维 CLI（`doctor`、`fsck`、`maintenance`、`backup`、`set-password`、`disable-2fa`、`disable-captcha`、`clear-custom-code`、`redetect-models`、`verify-proxy`、`migrate`、`version`），支持从 blessing-skin-server 无损迁入（保留账号、角色、UUID、12 种旧密码哈希与皮肤文件）。
- **扩展与可发现性**：Ed25519 签名的插件市场（goja 宿主、守卫与持久任务）和免构建主题市场；首页与皮肤详情页支持服务端渲染，自带 sitemap、`robots.txt`、`llms.txt` 与可选 IndexNow 提交。

## 界面与场景

<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/hero-join-flow.png">
    <img src="docs/assets/hero-join-flow.gif" width="960" alt="启动器已登录账号，点击进服后免密码直接进入服务器">
  </picture>
</p>

### 核心流程预览

<table>
  <tr>
    <th width="33%">拖拽上传皮肤与 3D 预览</th>
    <th width="34%">面板部署自检</th>
    <th width="33%">引用清点与下架留证</th>
  </tr>
  <tr>
    <td>
      <picture>
        <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-upload-skin.png">
        <img src="docs/assets/card-upload-skin.gif" alt="拖拽 PNG 上传皮肤，出现预览与进度后落到列表首行">
      </picture>
    </td>
    <td>
      <picture>
        <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-diag-check.png">
        <img src="docs/assets/card-diag-check.gif" alt="管理面板重新运行部署自检，显示各项状态并可触发测试邮件">
      </picture>
    </td>
    <td>
      <picture>
        <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-refcount-block.png">
        <img src="docs/assets/card-refcount-block.gif" alt="仍有角色和衣柜引用的举报皮肤拒绝直接删除，改为下架并保留证据">
      </picture>
    </td>
  </tr>
</table>

### 场景合影与四种天色（可选 `wzbc-campus` 主题包）

以下机位来自可选主题包 [`examples/themes/wzbc-campus/`](examples/themes/wzbc-campus/)（`/photo` 默认关闭；导入启用后另带首页背景与顶栏标志，不改动站点配色，四种天色照常切换）。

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

## 快速部署

需要 Docker Engine 与 Compose v2 插件，以及 `openssl` 生成密钥。下方命令拉取上游公开镜像 `ghcr.io/yimingzhanshen/skin-nexus:latest`，无需登录 GHCR，也不会碰已有站点；若需部署本仓库的最新改动，可按 [架构与开发](#架构与开发) 从源码构建。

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

打开 `http://<主机>:8080/setup` 完成一次性安装向导（创建超级管理员、设置站点名与皮肤域名）；完成后 `/setup` 永久返回 404。若留空 `SKIN_SETUP_TOKEN`，站点未初始化时每次启动会打印随机令牌到日志。升级前请先备份数据库与 `skin-data` 卷，随后拉新镜像重启即可：

```bash
docker compose -f docker-compose.quickstart.yml pull && docker compose -f docker-compose.quickstart.yml up -d
```

### 常用环境变量

| 变量 | 快速开始必填/默认 | 用途 |
| --- | --- | --- |
| `SKIN_BASE_URL` | 必填 | 站点公开地址，用于皮肤链接、页面地址与默认 OIDC issuer，上线前定好 |
| `SKIN_DB_PASSWORD` | 必填 | 内置 MySQL `skin` 用户密码 |
| `SKIN_DB_ROOT_PASSWORD` | 必填 | 内置 MySQL root 密码 |
| `SKIN_ADMIN_TOKEN` | 快速开始必填 | 管理端点机器令牌（`X-Admin-Token`）；留空则关闭机器令牌通道 |
| `SKIN_SETUP_TOKEN` | 可选 | `/setup` 一次性安装令牌，防止空站被抢先初始化 |
| `SKIN_DATA_DIR` | `/data`（源码默认 `./data`） | 数据根目录：皮肤与披风文件、主题包、签名密钥、日志与备份 |
| `SKIN_MOJANG_FALLBACK` | `1`（开启） | 本地未命中时查询 Mojang 官方 sessionserver；面板可动态覆写 |
| `SKIN_PORT` | `8080`（仅 Compose） | 映射到容器 8080 的宿主机端口 |

上线前两件事：

1. **反向代理**：正确转发 `X-Forwarded-Proto` 与 `X-Forwarded-For`（按需配置 `SKIN_TRUSTED_PROXIES`），**禁止公网访问 `/internal/`**，也不要将 8080 端口直接暴露到公网。
2. **备份签名密钥**：首次启动会生成 `/data/sign-key.pem`（启用 OIDC 时另有 `oidc-key.pem`），务必连同 `skin-data` 卷与数据库一并备份。

### 从 blessing-skin-server 迁移

仓库自带虚构演练夹具 [`demo/legacy`](demo/README.md)（3 个账号、3 个角色、4 份皮肤、2 个邀请码，密码 `demo1234`），可先只读体检再导入，完整手册见 [`docs/migration.md`](docs/migration.md)：

```bash
cd server
go run ./cmd/skin-nexus migrate preflight --env ../demo/legacy/.env --textures ../demo/legacy/textures
go run ./cmd/skin-nexus migrate import \
  --source-dsn sqlite:$(pwd)/../demo/legacy/legacy.db \
  --target-dsn sqlite:/path/to/skin-nexus.db \
  --source-prefix legacy_ \
  --textures-src ../demo/legacy/textures \
  --textures-dst /path/to/skin-nexus-textures \
  --dry-run
```

## 校外邀请码申请

社团官网或可信转发服务可将校外申请提交到皮肤站，无需 SMTP 发信或验邮，完整契约见 [`docs/invite-applications.md`](docs/invite-applications.md)：

- **提交与查询隔离**：内部服务通过 HMAC-SHA256 签名调用 `POST /internal/v1/invite-applications` 提交申请；申请人凭浏览器本地生成的随机令牌通过 `POST /api/v1/invite-applications/receipt` 查询进度与结果（等候 7 天，决定后保留 48 小时，注册核销即停止展示）。
- **密钥配置与反代限制**：配置 `SKIN_INVITE_KEY_ID`（1–32 位小写字母、数字或短横线）与 `SKIN_INVITE_SECRET`（独立 32 字节小写 hex 密钥，禁止复用 `SKIN_ADMIN_TOKEN`）；**公网反向代理必须拦掉 `/internal/`**。
- **站内通知与同事务审计**：新申请会向全部管理员发送站内通知，管理员在「管理 → 校外申请」审核。通过或拒绝与审计日志在同一事务落库（`invite_application_approve` / `invite_application_reject`），拒绝理由记入审计，称呼、邮箱与邀请码不进审计。
- **数据库迁移**：三套 DDL 树已同步新增 `0041_invite_applications.sql`（MySQL / MariaDB / PostgreSQL / SQLite）。

## 架构与开发

### 仓库目录

| 路径 | 用途 |
| --- | --- |
| [server/](server/) | Go 后端：`cmd/skin-nexus`（服务与运维 CLI）、`cmd/skin-plugin`（打包签名 CLI）、`internal/` 模块与 `migrations/` 三套 DDL 树 |
| [web/](web/) | Vue 3 + Vite 前端（`npm run build` 输出至 `web/dist`） |
| [docs/](docs/) | VitePress 文档站与部署、迁移、协议、插件与主题手册 |
| [examples/](examples/) | 示例插件（含天色跟随样例 `hello-ui`）与校园图片主题包 `themes/wzbc-campus/`（合影场景、首页背景、顶栏标志） |
| [demo/](demo/) | blessing-skin-server 迁移演练夹具 |
| [scripts/](scripts/) | 文档一致性、多语言、天色对比度、可访问性与主题契约校验脚本 |
| [docker-compose.quickstart.yml](docker-compose.quickstart.yml) | 一键快速开始 Compose 文件（另见 [docker-compose.yml](docker-compose.yml)） |

### 常用开发与验证命令

工具链要求 Go 1.26 与 Node.js 22。

```bash
# 后端构建、静态检查与单元测试
cd server && go build ./... && go vet ./... && go test ./...

# 前端依赖、测试与构建
cd web && npm ci && npm test && npm run build

# 仓库一致性与文档闸门（仓库根目录执行）
node scripts/check-docs.mjs
node scripts/check-locales.mjs
node scripts/check-sky-contrast.mjs
node scripts/check-a11y.mjs

# 文档站构建
cd docs && npm ci && npm run docs:build
```

如需运行数据库集成测试，提供可达测试库 DSN：

```bash
cd server && SKIN_TEST_DSN='user:pass@tcp(127.0.0.1:3306)/skin_nexus_test?parseTime=true' \
  go test -tags integration ./internal/store/
```

## 文档索引

| 我想看…… | 文档 |
| --- | --- |
| 部署、全量环境变量、反代与备份 | [`docs/deploy.md`](docs/deploy.md) · [在线文档站](https://docs.skin.yimingzhanshen.cn/deploy) |
| 从 blessing-skin-server 迁移 | [`docs/migration.md`](docs/migration.md) · [`demo/README.md`](demo/README.md) |
| 校外邀请码申请接口与私链契约 | [`docs/invite-applications.md`](docs/invite-applications.md) |
| 源码构建、CI 与本地自检 | [`docs/build.md`](docs/build.md) |
| 协议兼容矩阵与竞品源码对照 | [`docs/compat-matrix.md`](docs/compat-matrix.md) · [`docs/competitor-analysis.md`](docs/competitor-analysis.md) |
| 插件开发、签名与发布 | [`docs/plugin-spec.md`](docs/plugin-spec.md) · [`docs/plugin-publishing.md`](docs/plugin-publishing.md) |
| 主题包制作与场景合影配置 | [`docs/theme-spec.md`](docs/theme-spec.md) |
| 启动器对接与按服接入模块 | [`docs/launcher-api.md`](docs/launcher-api.md) · [`docs/server-access.md`](docs/server-access.md) |
| 迭代变更日志 | [`docs/CHANGELOG.md`](docs/CHANGELOG.md) |

当前版本：v0.7.0。最新进展：已完成 V4 一二期界面改版（四种天色、零抖动导航与手机底栏、更衣间、衣柜与皮肤库、列表外层缩略图、场景合影、插件天色跟随）以及校外邀请码申请与同事务审计落地；完整记录见 [`docs/CHANGELOG.md`](docs/CHANGELOG.md)。

## 边界与许可

### 使用边界

- **本地磁盘存储**：皮肤、披风与站点数据存在 `SKIN_DATA_DIR` 下，不提供 S3/OSS/COS 对象存储适配或 CDN 刷新接口，请连同数据库一起备份。
- **登录协议范围**：面向 authlib-injector 兼容启动器与 OIDC 设备码启动器，不提供 `/publickeys` 与证书族，也不内置微软/正版账号绑定（正版档案仅通过 Mojang sessionserver 兜底查询）。
- **可选模块默认关闭**：场景合影（`/photo`）、OIDC、MUA Union、按服接入、通行密钥、人机验证、IndexNow 与 `/metrics` 均需显式开启。
- **迁移只进不退**：数据库 schema 迁移仅向前推进，升级前务必备份。

### 致谢、许可与声明

- **上游项目**：基于 [YimingZhanshen/skin-nexus](https://github.com/YimingZhanshen/skin-nexus) 开发，`Copyright (c) 2026 YMZS (YimingZhanshen) and SkinNexus contributors`。
- **社团维护**：本仓库由 [WZBCMC/skin-nexus](https://github.com/WZBCMC/skin-nexus) 维护。问题反馈请提 [GitHub Issues](https://github.com/WZBCMC/skin-nexus/issues)，请勿公开个人资料、邀请码或申请查询链接。
- **开源协议**：源码按 [AGPL-3.0](LICENSE) 许可发布。参与贡献、社区准则、治理方式与漏洞披露见 [`CONTRIBUTING.md`](CONTRIBUTING.md)、[`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md)、[`GOVERNANCE.md`](GOVERNANCE.md) 与 [`SECURITY.md`](SECURITY.md)。
- **免责声明**：温州商学院 Minecraft 社团（WZBC MC）校园场景素材仅用于社团展示，未经学校官方背书。本项目并非 Minecraft 官方产品，未获 Mojang 或 Microsoft 批准，也与其无隶属关系。
