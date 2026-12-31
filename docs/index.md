---
layout: home
title: SkinNexus — 自托管 Minecraft 皮肤站
description: Self-hosted Minecraft skin server in one Go binary — Yggdrasil external auth, lossless migration from blessing-skin-server, signed plugin and theme market.

hero:
  name: SkinNexus / 肤枢
  text: 自托管 Minecraft 皮肤站
  tagline: Go 单二进制 · Yggdrasil 外置登录与玩家管理 · 从 blessing-skin-server 无损迁移，玩家 UUID 不变、旧密码继续可用
  actions:
    - text: 快速开始
      link: /deploy
      theme: brand
    - text: 迁移指南
      link: /migration
      theme: alt
    - text: GitHub
      link: https://github.com/YimingZhanshen/skin-nexus
      theme: alt

features:
  - title: 无损迁移
    icon: '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M8 3 4 7l4 4"/><path d="M4 7h16"/><path d="m16 21 4-4-4-4"/><path d="M20 17H4"/></svg>'
    details: 从 blessing-skin-server 迁入：主键保留、玩家 UUID 不变、旧密码继续可用。preflight 只读体检 → dry-run 只读预演 → import 实跑，跑前备份、跑完对账；回滚按手册恢复备份，另附虚构数据演练夹具。
  - title: 外置登录开箱即用
    icon: '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 3h4a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2h-4"/><path d="m10 17 5-5-5-5"/><path d="M15 12H3"/></svg>'
    details: Yggdrasil 协议兼容 authlib-injector，启动器免密登录直接进服；内置 OIDC 提供者（含设备码流程），对接 SJMCL 等社区启动器。
  - title: 账号安全与站长治理
    icon: '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/></svg>'
    details: TOTP 两步验证与一次性备用码、登录设备管理与撤销；通行密钥（WebAuthn）、人机验证（Turnstile / hCaptcha / reCAPTCHA v2）默认关闭，按需开启；第三方登录由插件提供，核心不内置提供商。面板带审核与举报处置、审计日志与部署自检；材质像素定模型，违规下架留证并阻止重传，被引用时删除前先清点引用。
  - title: 部署与运维
    icon: '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m4 17 6-5-6-5"/><path d="M12 19h8"/></svg>'
    details: Go 单二进制或 Docker Compose 部署，数据库可选 MySQL / MariaDB / PostgreSQL / SQLite，小站用 SQLite 即可起步。统一 CLI 提供 doctor、backup、maintenance、set-password、disable-2fa 等应急入口；SQLite 迁移前自动快照、日志轮换、诊断包导出与维护模式均已提供。
  - title: 插件与主题生态
    icon: '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m7.5 4.27 9 5.15"/><path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z"/><path d="m3.3 7 8.7 5 8.7-5"/><path d="M12 22V12"/></svg>'
    details: 插件市场与主题市场使用 Ed25519 签名包分发，两套独立密钥；主题包可声明亮/暗配色，切换主题即整站换肤；插件可挂路由、UI 插槽与后台任务。
  - title: 对搜索引擎友好
    icon: '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>'
    details: 首页与材质详情页服务端渲染，sitemap 与 llms.txt 齐备；本站文档即部署在 Cloudflare Pages 的 VitePress 站点。
---

## 35 秒看完它

<video controls preload="metadata" poster="/promo/skinnexus-tour-poster.png">
  <source src="/promo/skinnexus-tour.mp4" type="video/mp4">
</video>

五段各演一件事：登录一次直接进服、面板内置部署自检、违规处置的引用清点、拖拽上传换肤、迁移的只读预演。
字幕已烧录，无音轨——界面里的文案与代码同源，性能数字只在文字里给，不做成画面。

## 适合谁，不适合谁

**适合**：离线模式社区服服主与皮肤站站长；从 blessing-skin-server 迁移、希望保留玩家 UUID 与旧密码的站长；想低成本上线的个人与小团队——用 Go 单二进制或 Docker 部署，SQLite 即可起步。

**不适合**：期望官方正版账号登录/绑定或 Mojang 全托管的场景——本站账号体系自建（邮箱/密码 + 可选 TOTP/通行密钥），外置登录面向 authlib-injector 兼容启动器，官方 sessionserver 仅用于 `profile`/`hasJoined` 兜底查询。纹理与站点文件落本地卷（`SKIN_DATA_DIR`），无对象存储适配器或 CDN 自动刷新；公开接口不含 `/publickeys` 与证书族。

## 文档导航

- [部署运维](deploy.md) —— Docker 或裸二进制上线、环境变量全表、反代与备份
- [服务器接入](server-access.md) —— 可选模块：服主建凭据、配按服验证、看进服时间线；平台管租户、配额与宽限期删除
- [从 blessing-skin-server 迁移](migration.md) —— preflight、dry-run、实跑对账与回滚，含切流断言
- [知识手册](handbook/index.md) —— 80 篇架构与模块文档（含架构图）
- [插件规范](plugin-spec.md) · [主题规范](theme-spec.md) · [启动器 API](launcher-api.md)
- [竞品源码分析](competitor-analysis.md) · [变更日志](CHANGELOG.md) · [迁移演练夹具](https://github.com/YimingZhanshen/skin-nexus/tree/main/demo)

**English**: SkinNexus is a self-hosted Minecraft skin server in one Go binary — Yggdrasil
external auth for authlib-injector, a lossless migration path from blessing-skin-server
(primary keys, player UUIDs and legacy password hashes preserved), and a signed plugin and
theme market. Deploy with Docker or a bare binary on MySQL / MariaDB / PostgreSQL / SQLite.
