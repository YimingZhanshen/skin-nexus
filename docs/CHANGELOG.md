---
description: "SkinNexus 变更日志：按日期倒序的迭代历史，只记要点，开发细节见对应 commit。"
---

# 变更日志

> 迭代历史，按日期倒序。**格式规范**：每天一条 `## YYYY-MM-DD · 主题`；跨天开发周期合并为一条
> 并在标题注明区间；同日多轮用粗体行内标记（**同日N轮（主题）**），不进目录；体量与当日提交量
> 相称——只记「改了什么 / 为什么 / 行为变化」，验证过程一句话。开发细节见对应 commit；
> README 状态行只留一句话摘要。

## 2027-01-02 · 修复 OIDC 设备码验证链接为相对路径

- `/device_authorization` 直接调用 zitadel 的 `op.DeviceAuthorizationHandler(p.live)`，绕过了引擎路由中间件，请求 context 中没有 issuer；zitadel 用 `IssuerFromContext` 拼 `verification_uri`，空 issuer 使响应退化成 `/device` 与 `/device?user_code=…`，PCL CE、SJMCL 等启动器据此调 `OpenWebsite` 时报「不是有效的网址，必须以 http 开头」。现在在该路由注入与引擎路由相同的 issuer（`p.engine.IssuerFromRequest(r)`），响应恢复为 `https://<站点>/device` 与 `https://<站点>/device?user_code=…`；`liveDevice` 保留，面板可配的设备码有效期与轮询间隔仍即存即生效。
- `contract_test.go` 的 `TestDeviceFlowEndToEnd` 补断言：`verification_uri` 必须等于 `issuer + /device` 的绝对地址，`verification_uri_complete` 必须是同一地址带 `user_code`。验证：`go test ./internal/oidc` 通过。
- 回归起始提交 `3977536`（2026-11-13，首次随 v0.7.0 发布）。

**同日2轮（全量审计修复）**：对「启动器登录 → 选角色 → 进服」主链路及周边做了一轮只读审计，逐条实测复现后集中修复；行为变化如下。

- OIDC / 启动链路：删除角色时同步吊销绑定该角色的 OIDC access/refresh 授权（legacy ygg token 仍清空 `selected_pid`），不再把玩家卡在 `player.not-match`，也不让旧令牌落到其他角色；`/oauth/revoke` 支持撤销 refresh token，`/oauth/introspect` 对已撤销或过期的 access token 返回 `active:false`、对有效令牌补齐 claims；设备码不再在客户端认证前被消费，过期的已批准设备码不可再兑换，批准时校验所选角色归属当前用户；refresh 保留原始 `AuthTime`，且新令牌写入与 ID token 签发改为同一补偿事务——签发失败会删除未交付的新 refresh、恢复旧 refresh，不再吃掉授权；密码修改/重置、管理员吊销与网页退出登录会同时吊销 OIDC 授权；`/api/yggdrasil/validate` 在邮箱验证门禁开启时与其他进服路径一致拒绝未验证账号。
- 网页认证：通行密钥登记与登录要求 UV（`VerificationRequired`），无 UV 的断言不再被接受，也不会跳过已启用的两步验证；仅修改昵称或重复提交当前邮箱不再清除 `email_verified`；关闭两步验证、生成备份码、修改密码接入敏感操作限流，关闭两步验证后清理其余会话；改密/重置后的吊销任一步失败不再返回成功（返回 500 并带 `password_changed:true`，同时逐项写审计），重置密码先哈希再以单事务消费令牌并写入新密码；补齐新增审计动作的中英文面板标签。
- 插件与管理事件：插件路由请求体不再把非法 JSON/尾随内容误报为 413 `plugin.body_too_large`，现为 400 `plugin.body_invalid`（超限仍 413）；账号桥未认证/无权限/不可用时返回正常 `{ok:false}` 错误信封而非抛出 503，非 `AccountError` 的内部错误不再把 `err.Error()` 原文透传给插件；管理员改名/删除角色会发出 `player.renamed` / `player.deleted` 事件，换绑角色归属前检查 `player.owner.check` 护栏（默认拒绝，放开后可执行）。`docs/plugin-spec.md`、`docs/handbook/事件总线与钩子.md` 同步更新。另在插件市场仓库修复启动器对接插件 1.0.2：业务错误码不再一律映射为 500、保留 `details` 映射、严格校验 `textureId`（缺省/null/非整数不再静默清皮肤）。
- 数据生命周期：后台维护任务新增 `PurgeExpiredOIDC`，定期清理过期的 access/refresh/device 行以及已失效的授权请求，OIDC 四张账本不再无限增长。
- 验证：`go build ./...`、`go vet ./...`、`go test ./... -count=1` 全部通过；`node scripts/check-docs.mjs` 与 `node scripts/check-locales.mjs` 通过。新增回归测试覆盖上述各条（`internal/oidc/lifecycle_hardening_test.go`、`internal/store/oidc_lifecycle_test.go`、`internal/webapi/{passkey_uv,profile_email,security_hardening}_test.go`、`internal/ygg/{signout_oidc,validate_gate}_test.go`、`internal/plugin/{route_body,account_error,launcher_errors}_contract_test.go`、`internal/adminapi/playermgmt_events_test.go` 等）。

**同日3轮（SJMCL / WZBC Launcher 契约对齐）**：逐行对照两个玩家侧启动器的 OIDC 实现与 yggdrasil-connect 契约，修复「能登录但进不了服 / 令牌权限过宽 / 审批页与 API 不一致」的偏差。

- 令牌贯通：经 `/api/yggdrasil` 解析的 OAuth access token 现在必须同时带 `Yggdrasil.Server.Join` 与 `Yggdrasil.PlayerProfiles.Select` 两项 scope，只有 `Server.Join` 不再足够；`sessionserver/join` 拒绝未绑定角色（`selectedProfile` 为 0、NULL 或已删除）的令牌，不能再借未绑定的旧令牌顶替任一自有角色；refresh 不允许把已绑定角色改绑到另一角色，未绑定的旧 refresh 仍可在首次刷新时选角，绑定令牌不传 `selectedProfile` 时保持原绑定。
- 档案 claims：id_token 与 userinfo 的 `selectedProfile` / `availableProfiles` 改为按 scope 输出——仅 `Select`（带可选 `Read`）给 `availableProfiles` + 已绑定的 `selectedProfile`，仅 `Read` 只给 `availableProfiles`，两者皆无则都不给；userinfo 补 `aud`（与 id_token 同源，为 `[站点 Yggdrasil audience, client_id]`），WZBC Launcher 的 `YggdrasilConnectClaims` 可正常反序列化；id_token 的 `aud` 在传入 audience resolver 为空列表时回退到共享 client 的 audience。
- 设备审批：多角色账号在 `/device` 页面必须选一个所属角色，对应 POST 与 `/api/v1/oidc/device/submit` 同规则；单角色自动绑定；零角色拒绝。所有校验都在把设备码置为已批准之前完成，无 JS 回退页与直接调 API 都无法再批准出没有 `selectedProfile` 的令牌。
- 删角吊销：管理员删除角色（及用户自助删除自己的角色）在同一个事务里把绑定该角色的 OIDC access 标为已撤销、refresh 标为 `revoked=1`，防止 `selected_pid` 清空后旧授权还能换角或刷新；其他角色的授权不受影响，legacy `ygg_tokens` 行为不变（仍置空 `selected_pid`）。
- 同步说明：`docs/launcher-api.md`、`docs/compat-matrix.md` §1/§2、`docs/deploy.md`、`README.md`、`README.zh.md` 更新令牌 scope、角色绑定、设备审批与删角吊销语义。回归测试：`internal/oidc/launcher_contract_test.go`、`internal/ygg/join_binding_test.go`，并更新 `internal/oidc/audience_test.go`、`internal/store/oidc_lifecycle_test.go`。
- 验证：`go build ./...`、`go vet ./...`、`go test ./... -count=1` 全部通过；`node scripts/check-docs.mjs`、`node scripts/check-locales.mjs` 通过；`web` 的 `npm test` 与 `npm run build` 通过。

## 2027-01-02 · 样例主题包改为虚构插画，移出校园素材

- 删除 `examples/themes/wzbc-campus/`：原来的校园场景样例包含社团徽标与学校实景照片，是下游专属素材，不适合随上游通用发行版分发（素材仍在下游仓库保留）。
- 新增 `examples/themes/sample-gallery/`（`sample-gallery` 1.0.0）：全部图片为程序绘制的虚构插画——首页四种天色背景与「灯塔岬角」镜像同图、以及湖畔木屋、林间小径、街角灯下共四个合影机位，外加一枚自绘顶栏标志；`inject` 留空，不改配色，四种天色照常可用。可当模板改写或替换为自己的场景。
- 同步更新 README（中英）的场景说明与四张预览图、`docs/deploy.md`、`docs/theme-spec.md`、`CONTRIBUTING.md` 与 `pictures_test.go` 的样例包加载断言。历史条目里提到的旧样例包名称保留原样，指代当时的改动。
- 主题契约与解析代码（`photo_scenes`、`landing_backgrounds`、`brand_logo` 与相关校验）零改动。验证：`go test ./internal/theme` 通过（含样例包经真实扫描路径加载的断言）。

## 2027-01-02 · 首页中文标语恢复通用表述

- `landing.tag` 的中文恢复为「自托管的 Minecraft 皮肤站：账号、皮肤与签名密钥均由本站自主保管」，与英文 `landing.tag` 的自托管定位一致。此前下游把首页标语改成了特定社团的名称与口号，不适合随上游通用发行版分发；`landing_hero_test.go` 同步恢复为要求中文标语以自托管主张开头。
- 只改中文文案与对应测试断言，不涉及页面结构、样式、其他语言键或主题契约。验证：`go test ./cmd/skin-nexus ./internal/webi18n` 通过。

## 2027-01-02 · 移除校外邀请码申请

- 该模块依赖下游社团官网转发与独立共享密钥，不属于上游通用发行版的能力；整体移除申请提交、申请人查询、管理员审核、站内通知及相关审计动作，并删除 `docs/invite-applications.md`。邀请码生成、核销与旧名单码仍按原规则工作。
- 删除三套 DDL 树的 `0041_invite_applications.sql`，不再读取 `SKIN_INVITE_KEY_ID` / `SKIN_INVITE_SECRET`。跑过该迁移的库会留下 `invite_applications` / `invite_nonces` 两张表及迁移标记，程序不再读写，也不自动删表。
- 同步回退邀请码表中只为申请服务的查询，以及启动深链在 401 时的保留逻辑（随审核页提交引入）；README（中英）、`docs/deploy.md`、`docs/migration.md` 移除相应章节、配置行与说明。V4 界面改版、官方主题适配与主题包字段不受影响。

## 2027-01-02 · 官方主题适配 V4 外壳（azure-glass 4.1.0 / ember-forge 1.1.0 / verdigris-atelier 1.1.0）

- 三个官方主题包（分发仓库 themes/）补上 V4 外壳的样式：房间标签 `.room-tab` 三主题均 600 字重、选中只换色，滑动短线 `.rooms-ink` 与顶栏选中短线 `.topnav a::after` 换主题色（azure-glass 主色蓝、ember-forge 熔金琥珀渐变、verdigris-atelier 铜绿→铜橙渐变），手机底栏 `.dock` / `.dock-item` 上底、选中条与中格上传键配色（azure 白玻璃+蓝、ember 暗玻璃+熔金、verdigris 面板+铜绿）。旧的 `.user-side` / `.user-chip` / `.nav-group` 死块未动。
- azure-glass 4.1.0 移除旧版「管理面板顶部 dock」整段覆盖（`.admin-shell` / `.admin-side` / `.admin-nav-item` / `.admin-token`）：V4 管理后台是 scoped 的 210px 侧栏，旧覆盖会把它扳成横向两排导航；移除后侧栏仍是 `.card`，导航按钮继续吃 `.nav-item` 胶囊皮。ember-forge / verdigris-atelier 的 `.nav-item` 规则保留给管理侧栏用。
- 验证：`node scripts/check-theme-contract.mjs`（指向分发仓库 themes/）通过，三包无死令牌引用；临时静态台以合并后的 dist 样式 + 真实主题包按 V4 DOM 取 `getComputedStyle`，三主题 `.rooms-ink` / `.dock` 选中色与中格颜色均为各自主题令牌解析值，选中前后字重一致。
## 2027-01-01 · 主题包资源解析加固

- 主题包启动扫描、资源解析与令牌提取改为按目录项精确匹配名称且只接受普通文件，拒绝大小写不一致、目录与符号链接；与安装校验口径一致。验证：`go test ./internal/theme` 通过。

## 2027-01-01 · 修复皮肤库预渲染披风卡片图

- 无脚本版皮肤库列表的披风卡片不再请求只接受 skin 的 `/preview/<tid>`（原先必然 404），改用 `/textures/<hash>` 展示展开贴图，并以 2:1 比例完整显示；皮肤卡片行为不变。验证：`go test ./cmd/skin-nexus` 通过。

## 2027-01-01 · 头像预览补画皮肤外层

- 头像预览按外层皮肤可见区域补画夹克、袖口与裤腿，不再只显示内层；透明外层不改变结果，无外层的旧版 64×32 贴图逐字节不变。`RenderVersion` 升至 `"6"` 以刷新缓存预览。验证：`go test ./internal/avatargen` 通过。


## 2027-01-01 · 举报处置审计记录理由

- 举报处置接口（resolve / dismiss / hide）接受可选 `reason`：去除首尾空白、超过 500 字截断，随操作者与动作写入同一条审计 detail；hide 同时标注 `moderation: violation`。空理由不写 reason 键，原请求仍可用。验证：`go test ./internal/adminapi` 通过。

## 2027-01-01 · 场景合影修复与主题包图片

**同日第三轮（主题包的首页背景与顶栏标志）**

- `theme.json` 新增两个可选字段：`landing_backgrounds` 按天色给首页首屏换背景图，`brand_logo` 换顶栏标志，服务端页面与 SPA 一致。只带图片的包不注入 CSS，四种天色照常切换。缺图、没有脚本或加载失败时分别退回远山布景和默认 N 牌；浏览器图标与协议里的标志不变。字段见 `docs/theme-spec.md` §2。
- 文件名、扩展名、是否在包里、大小（背景 2 MiB、标志 512 KiB）在上传、打包与启动扫描时统一检查，报错带 `theme.json` 行号。
- 启动扫描与资源访问只认主题目录里大小写完全一致的普通文件，不再跟随符号链接，与打包、安装的规则一致。手工放进 `data/themes/` 的包若用符号链接，请换成真实文件。
- 背景图上盖一层当前天色的底色，`check-sky-contrast.mjs` 按纯黑与纯白两种最坏的图片核对首屏文字与顶栏，均不低于 4.5:1。
- `GET /api/v1/site-config` 在启用的主题包带标志时多一个 `brand_logo`。
- 样例包 `examples/themes/wzbc-campus/` 升到 1.1.0，加上四张首页背景与社团标志，四个合影场景不变。

**同日第一轮（场景合影复核修复）**

- 可选的位置与场景的站位数一致。此前只有一个站位的场景也给三个位置，选在后两个就不会画出来。换到站位更少的场景时，后面的人先补进前面的空位，站不下的会说明没有入镜，换回去就回来。
- 取景保证整排人从头到脚都在框内，横图导出方形也一样；图片不够大时用同一张图的模糊底色补边，不再把两端的人裁掉。校园场景与站内布景的取景不变。
- 「合影场景」设置的报错行号从输入框第一行数起，开头的空行也算。
- 主题包引用了包内没有的合影图片会被拒绝，上传、打包与启动扫描一致；`theme.json` 的报错带行号。

## 2026-12-31 · 前端改版两个阶段与下游后端优化同步

**同日第四轮（前端改版第二阶段）**

- 手机底部快捷栏：视口 ≤760px 时，「我的后台」底部有五格常用入口，与标题标签用同一份模型（`web/src/roomNav.js`），高亮一致，切换时位移 0px。
- 服务端缩略图补画衣服、袖子、裤腿外层（此前只画帽子层）；64×32 旧皮与外层全透明的皮肤逐字节不变。`RenderVersion` 升到 6，旧预览地址自然失效。
- 插件 iframe 跟随天色：切换天色时宿主发 `theme` 消息，不重新加载、不重发 `init`；`theme` 载荷多一个 `sky`。旧插件不处理这条消息也照常工作，颜色在刷新后才变。`hello-ui` 1.1.0 是样例，含来源与 nonce 核对。
- 皮肤库无脚本版的披风图改用 `/textures/<hash>`，不再请求必然 404 的 `/preview`；皮肤图带上渲染版本号。
- 场景合影（`/photo`，**默认关闭**）：选场景、点 + 选角色或皮肤，最多三人，可移走与撤回，保存为 PNG。背景跨域被拒时可以看、不能存，页面会说明。新增设置 `group_photo_enabled`、`group_photo_scenes`，主题包新增 `photo_scenes`，见 `docs/deploy.md` §2.13、`docs/theme-spec.md` §2。场景填错时报出行号，设置页的多行文本保存失败后保留已输入的内容。校园场景在 `examples/themes/wzbc-campus/`，主程序不含任何校园内容。
- 用词统一：界面上只说皮肤、披风、角色、衣柜、邀请码、进服，不再出现「材质 / 纹理 / 贴图」；手臂只说粗、细。接口字段、错误码与审计动作名不变。

**同日第三轮（前端改版复核修复）**

- 下架举报（`action=hide`）现在也把 `reason` 写进审计日志，此前只有「忽略」和「已处理」会写。
- 换装请求超时但服务端其实已保存时，按成功处理，「换回来」退回上一身，不再跳过一身。核对完成前不接受下一次换装；核对不了就收起「换回来」，直到重新读到角色或再存上一次，才以那时的穿搭为准记录下一步。
- 保存途中切换角色，记住的是后选的角色。

**同日第二轮（前端改版第一阶段）**

- 外观：默认四种天色（晴日、傍晚、雨天、晴夜）与圆角玻璃，首帧前定好，服务端页面与 SPA 共用同一份令牌、顶栏和布景。边缘折射只在桌面 Chromium 上启用，其它浏览器是磨砂或实底。装了主题包或自定义了 `--bg` 的站点不受影响。
- 导航：顶栏固定「我的后台、皮肤库、帮助」，未登录点「我的后台」先登录再进更衣间。后台左侧栏换成一排标题标签，360–1920px 八个宽度下来回切换，标签与顶栏位移 0px。「管理」不再误亮「账号」，重复的「消息」入口去掉。旧类 `.user-side`、`.user-chip` 随之消失，主题作者见 `docs/theme-spec.md` §4、§11。
- 更衣间：`/user/dashboard` 改为左 3D 角色、右衣柜，点一件就穿上并保存；没存上就换回原来那身并说明原因，成功后可以「换回来」。上传移到 `/user/upload`，启动器配置另有 `/user/access`。
- 衣柜改为网格陈列，只用静态缩略图；只有一个角色时不用再选人。皮肤库去掉外层卡片，桌面 10 列两行、手机 2 列，自己材质的管理操作收进「更多」。披风缩略图只裁朝外的一面，不再是整张展开图里的一小块。
- 材质详情页改为双栏：左边 3D 舞台可换动作、开关外层与自转、试穿站内公开披风；离屏停止绘制，WebGL 丢失能恢复，没有 WebGL 时显示静态图。
- 落地页：未登录展示站内公开皮肤，没有就用占位剪影，仓库不带任何皮肤贴图；登录后展示本人最近选中的角色。
- 接口（只增不改）：`GET /api/v1/me/players` 多一个 `SkinPreviewURL`；`POST /api/admin/v1/reports/{id}/resolve` 接受可选的 `reason`，写入审计日志。面板上的「忽略」必须填理由，「已处理」与解除下架都要再确认一次。
- 新增 `scripts/check-sky-contrast.mjs`，四种天色的文字对比度不低于 4.5:1，已接入 CI `docs` job。
- 当轮未做的校园合影、手机底部导航、文案统一与缩略图外层，见同日第四轮。

**同日第一轮（下游后端优化同步上游）**

**同日第二轮（竞品快照与文档同步）**

- 竞品源码快照刷新至 2026-12-31：`docs/competitor-analysis.md` 新增 AsterYggdrasil（Rust，`v0.1.0-beta.6`）维度对照；HRPAuth 按上游改名 Armorial，记录其拆出 Yggdrasil/皮肤面与 external-auth v1；补 PigeonSkin、KØRA（原 vitra）、neoskin-dotnet、mythic-mirror、valhalla 与插件侧 yggdrasil-connect 的增量；SkinNexus 列按 v0.7.0 复核（覆盖率实测 66.1%，账号安全、按服接入、IndexNow、SQLite 迁移前快照已计入，对象存储/CDN 仍为最大缺口）。
- `docs/compat-matrix.md` 增记协议侧 delta：authlib-injector PR #303 的可选 `serverRoutes` 发现（我方不下发该字段，ALI 头回退路径兼容）；yggdrasil-connect `e3a672a` 入站验签切到 SigV2（我方仍是 V1，hub 切 V2 会 403，记为待补）。仅文档，无代码改动。
- 中英文 README 的「其他项目」段同步新快照口径与 Armorial / AsterYggdrasil 表述。验证：`node scripts/check-docs.mjs` 通过。

- 将 `feat/backend-optimization`（34 个提交）与同期上游 `main`（统一 CLI、维护模式、死信任务、账号安全/2FA/通行密钥、外部登录、验证码、IndexNow 调度与提交账本、日志轮换、诊断包与备份等）完成合并，保留双方提交历史与原提交者。
- 冲突处置：`webapi` 站点配置沿用上游全量字段并保留下游 `Union` 原子指针读取与后台任务队列；`store.DeleteUser` 在上游新增表清理（TOTP、恢复码、登录挑战、外部身份/登录态、通行密钥与仪式）之上保留下游的玩家映射、衣橱引用与角色/UUID 锁序；插件卸载保留下游的暂存区原子移入与实例回收，再执行上游的外部登录态清洗；插件运行时以 `withContextTimeout` 统一 VM 准入与调用上下文，`login_provider` 回调改为在其内部导出值；IndexNow 取消时提前退出并把未触及分块记为失败；下游维护循环改名 `runMaintenanceLoop`，避免与上游 CLI `maintenance` 子命令的 `runMaintenance` 重名。
- 验证：`gofmt -l` 无输出；`go build ./...`、`go vet ./...` 退出码 0；`go test ./...` 退出码 0（52 个包 ok）。
- README 状态行（中英文）曾补记本次合并的后端加固内容。`docs/package-lock.json` 按安全公告升级 `js-yaml` 3.15.3、`minimatch` 11.0.31、`brace-expansion` 5.1.6、`@isaacs/nonrecursive-glob-match` 1.1.14，`npm audit --audit-level=low` 报 0 漏洞，文档构建与全部 docs 检查脚本通过。

## 2026-12-25 · 插件切换与批量更新

**同日第七轮（插件重新发现与配置修复）**

- 新宿主读取启用清单前先核对未决激活，锁定元数据后再读取配置和密钥。即使更换连接池，也能识别已提交的启用、轮换与删除操作。
- 清理旧密钥留下的空父对象，保留同级公开值。手动升级缺少必填项时，修复表单保留有效字段，保存时配置与声明一起提交，成功加载后才更新运行代码和守卫范围。
- 托管切换失败时按精确数值比较清单中的 JSON 数字，允许数据库改写等值的小数和指数形式。

**同日第六轮（激活确认、配置迁移与联盟投递顺序）**

- 启用中的插件激活结果未明时，拒绝全部已知守卫操作，直到完成对账。托管切换失败后，只有内容和启用状态都与已提交记录一致的旧包才能恢复运行。
- 非空配置缺少可信声明时禁止将旧值当作公开字段。保存结果存疑时，重载、启用和替换也先锁行重读。历史声明单独检查，清理歧义值后可保留其他设置升级。
- 改名在角色锁内复核旧名，过期请求返回 409。Union 在进程内按 UUID 有序投递建角、改名和退役通知，销号仍按账号整批接纳。
- 新增七组回归测试。Windows 与 Linux amd64 构建、两组 vet、46 个 Go 包测试、八个包的竞态检测、SQLite 集成、语言检查、前端构建和 210 项前端测试通过。Windows 跳过两个符号链接子测，SQLite 跳过四项其他引擎专用测试。

**同日第五轮（守卫恢复、旧配置与角色一致性）**

- 启用清单不可读时拒绝全部守卫操作，单个插件故障沿用已提交范围。候选包只有提交成功才能改变范围。孤立的切换日志保留诊断，不占安装名额。
- 修正包可替换声明不合规但受影响值已清理的旧包。缺失清单时先核对旧配置，无法安全迁移时保留原值。配置提交回执丢失后重新读取持久化值，元数据行缺失时密钥写入一并回滚。
- 建角在用户锁内检查名额，改名从同一事务取得 UUID。自助销号和管理端删号均在提交后将实际删除的角色交给 Union 退役队列。
- Windows 和 Linux amd64 构建、两组 vet、46 个 Go 包测试、7 个关键包竞态检测、SQLite 集成测试、语言检查、前端构建和 210 项前端测试通过。Windows 跳过两个符号链接子测，SQLite 跳过四项其他引擎专用测试。

**同日第四轮（插件启动与失败恢复）**

- 密钥读取或解密不完整时拒绝保存和覆盖旧配置。恢复密钥后，顶层和嵌套旧明文随激活事务迁入密库，已有密文优先。
- 暂存区清理失败时告警并继续加载。按持久化启用记录优先发现插件，损坏的切换记录不会挤掉已启用插件。
- 激活时保存拒绝守卫的实际注册范围。目录缺失、启动失败或替换和回滚失败时沿用拒绝策略。只有权限声明的旧版本在无法确定范围时保守拒绝全部守卫操作。

**同日第三轮（插件密钥、守卫与角色退役）**

- 旧版嵌套密钥在激活失败后仍可随掩码保存加密入库。拒绝数组元素的敏感标记和同一对象内仅大小写不同的密钥名。顶层密钥采用独立编码，兼容旧记录的精确读取。
- 插件在释放 VM 前完成结果转换。托管替换及失败恢复期间延续旧版守卫的拒绝策略。纹理咨询锁在调用方剩余时间内释放，结果不明时丢弃连接。
- 安装时检查文件写入、同步和关闭，按平台能力同步目录。新回滚点与回执核验完成后再删除旧副本。启动和彻底卸载时清理无持有者的暂存文件。
- 删除账号、删除角色和重映射按相同顺序锁定角色与 UUID。删角在锁内复核属主，并用事务实际删除的 UUID 通知 Union。
- 停机等待已接纳的 Go 钩子和在途插件任务，再关闭 Union 出站队列。签名密钥轮换退出时复核热启用状态。
- Windows 与 Linux amd64 构建、两组 vet、46 个 Go 包的普通与竞态测试、SQLite、MySQL、MariaDB 和 PostgreSQL 集成测试、语言检查及前端构建和测试通过。Windows 上两个符号链接子测因权限跳过。

**同日第二轮（插件恢复与资源管理）**

- 启用和重载与安装共用事务回执核对。重载在迁移前排空旧版回调和任务写回，无法确认提交结果时暂停该插件。升级失败保留上一次回滚点。
- 嵌套密钥按完整字段路径分开加密，后台只显示掩码。彻底卸载同时清除任务、回滚文件和配置，普通卸载保留数据。
- 恢复的任务等待账号与 Union 接线完成。嵌套 Guard 等待和 Union 拒收审计遵守调用方时限，生产任务租约为 90 秒，单步最多 30 秒。
- 插件资源在并发请求之间共享只读内容，正文缓冲总计最多 64 MiB。HEAD 和命中缓存的 304 跳过正文读取。停机时取消渲染排队并等待共享渲染结束。
- Windows 与 Linux amd64 构建、两组 vet、46 个 Go 包的普通与竞态测试、SQLite 与 MariaDB 集成测试、语言检查及前端构建和测试通过。Windows 上两个符号链接子测因权限跳过。

**首轮（事务激活与批量更新）**

- 插件按安装事务恢复中断的切换，隔离损坏的日志和目录。入口写入随激活提交，回滚恢复公开配置并校验数据版本。静态资源只读取已提交的版本。
- 执行前替换 VM 不再消耗任务重试次数，缺少处理函数的任务暂停等待恢复。脚本结果转换中的原生调用遵守同一超时预算。
- 注销前按顺序锁定全部角色，穿戴选择器与写入统一检查可见性。Union 在事务内分批更新 UUID，停机时等待共享读取和有时限的访问日志写入结束。
- 验证通过 Windows 与 Linux amd64 构建、两组 vet、46 个 Go 包的普通与竞态测试、六种数据库的 16,000 对 UUID 批量更新测试和语言检查。Windows 主机缺少创建符号链接的权限，资源边界测试仅跳过该子项。

## 2026-12-24 · 后端并发优化与上线前修复

- 优化页面和渲染缓存、批量查询、签名复用与材质处理，限制后台队列、限流表和网络资源占用。
- 用户名限流表满载时仍按账号处理 Ygg 注销，保持 204 响应。找回密码邮件无法入队时，原有效链接继续可用。
- 插件账号桥同步触发的 Guard 在独立 VM 中执行。启停和启动时同步任务状态，按插件串行保存配置，加载失败保留原值，回滚恢复对应版本的来源、信任等级、签名者与摘要。
- 停机时 HTTP 最多用八秒排空请求，后台队列、插件任务与激活恢复共用自停机起算的九秒宽限期。到期发出取消信号，待处理器与工作协程退出后再关闭数据库。
- 穿戴与删除按相同顺序锁定并复核材质、衣柜和角色，统一更新时间。哈希锁的本地等待和数据库等待共用五秒。Union 签名材料与版本在同一事务中保存，失败后自动重试。
- 验证通过 Windows 与 Linux amd64 构建、两组 vet、46 个 Go 包、独立 SQLite 集成测试、六包基准及语言检查。

**同日第 2 轮（故障恢复与并发一致性）**

- 插件升级在验证配置和各 VM 后事务提交迁移与元数据，重启时恢复中断的目录切换并核对内容。加载失败后仍可持久禁用。脚本注册限于入口执行期，结果转换也受超时控制。
- 任务等账号服务就绪再领取，停机时完成取消或由租约恢复收尾。数据库关闭前取消并等待共享查询。
- 穿戴、衣柜、头像、注销与材质删除统一加锁顺序并复核引用。Union 支持 16 MiB 以内的签名批次，推送与轮换共用版本发布逻辑。
- 验证通过双平台构建、两组 vet、46 个 Go 包、SQLite 集成、六包定向竞态与语言检查，并在各支持数据库版本上重复五轮并发写入测试。
## 2026-12-21 · 运维逃生口：统一 CLI、维护模式与死信任务

- **统一 CLI**：`main.go` 的串式 `os.Args[1] == ...` 分发改为子命令表（`server/cmd/skin-nexus/cli.go`），
  新增 `help`/`-h`/`--help` 与 `doctor`、`set-password`、`clear-custom-code`、`maintenance`；未知首参
  打印用法并退出码 2（不再误把服务拉起来），`<命令> -h` 退出码 0。`doctor [--json]`（`internal/doctor`）
  只读检查十项——配置、未识别的 `SKIN_*` 变量、数据库连通与引擎版本、待执行迁移（新增只读
  `migrate.PendingFiles`）、数据目录可写、前端静态资源、Yggdrasil 签名密钥指纹（不生成新钥）、
  信任 keyring、SMTP 配置（不联网）、插件清单——有 `fail` 时退出码 1。`set-password <邮箱|昵称|uid>`
  只从 stdin 读新密码（≥8 字符），成功后吊销该用户全部网页会话、Yggdrasil 令牌与 OIDC 授权并写审计
  `cli_set_password`；`clear-custom-code` 只清 `custom_css`/`custom_js`/`custom_head_html` 三项；
  `maintenance [on|off|status]` 读写维护开关并写审计 `cli_maintenance`。
- **维护模式**（`internal/maint`）：面板「站点维护」组三个设置（`maintenance_enabled`、
  `maintenance_block_protocols`、`maintenance_message`）。门在 `securityHeaders`/访问日志之内、
  站点根路由之外，对选项做 2 秒 TTL 缓存——面板或 CLI 改完数秒内生效，无需重启。开启后：管理员
  （带管理员会话）照常使用全站，SPA 顶部显示维护提示条并链接到维护设置；访客的页面回 503 内联
  维护页（站名 + 消毒后的 Markdown 说明 + 60 秒自动刷新 + 管理员登录链接 `/login`），`/api/*`
  回 503 JSON 错误码 `maintenance.site`；登录/找回密码/邮箱验证/重建安装/健康探针/SEO 文件/静态
  资源保持开放；游戏协议（Yggdrasil、纹理、头像、CustomSkinAPI 等）默认照常，勾选第二个开关后
  一并停用（Yggdrasil 回 503 沿用冻结错误体，其余协议端点回 503 纯文本）。所有维护响应
  `Cache-Control: no-store`；SPA 支持 `/login` 直达登录卡。
- **死信任务**（jobs）：store 新增 `Delete`（仅 `failed` 可删）与 `RetryFailedBefore`（按 `as_of`
  截止时间批量重置）；管理 API 开放单删、重试（未加载插件的任务回 409 `job.retry_unavailable`）、
  批量重试与批量删除（只处理 `as_of` 之前已存在的死信，跳过插件未加载的行）；面板「任务队列」
  补齐操作列（取消/重试/恢复/删除/批量/只看失败）与列宽（`colgroup` 固定列宽，操作按钮不再被裁切）。
- 验证：`gofmt` / `go build` / `go vet` / 全量 `go test` 通过；前端构建、单测（210 项）与
  `check-locales` 通过；隔离 SQLite 实例真机走通维护页/503/管理员提示条/关闭恢复与死信重试/删除/
  批量，`doctor --json` 在验收实例输出十项健康报告。
- **同日二轮（日志轮换、诊断包与迁移前备份）**：
  - **日志落盘**（`internal/logx`）：启动后在 `<data>/logs/skin-nexus.log`（文件 0600、目录 0700）
    追加写一份与 stderr 同内容的日志，按大小轮换为 `.1`…`.N`。默认单文件 10 MB、保留 5 份；面板
    新增「日志文件」组（`log_max_file_mb` 1–100、`log_max_files` 2–20），保存即热更新上限并裁掉
    多余旧文件。文件写失败不影响请求（返回错误、60 秒节流告警一次），目录建不出来时退回仅 stderr。
  - **诊断包与日志查看**：管理 API 新增 `GET /api/admin/v1/diagnostics/logs`（级别/关键字筛选，
    按「文件 + 偏移」游标从新到旧翻页，只读 `<data>/logs` 下固定文件，单次最多 500 行、8 MB 扫描）
    与 `GET /api/admin/v1/diagnostics/export`（zip 固定 7 个文件：summary/settings/env/plugins/jobs/
    logs/tail.log/README.txt，写审计 `diagnostics_export`）。导出前统一脱敏（`internal/redact`）：
    数据目录路径、URL 凭据、查询里的 token/code/secret、Bearer、JWT、邮箱与公网 IP 换占位符，
    私网/环回地址保留，secret 设置项只给「是否已设置」。面板「运行状态」页新增服务日志区（级别
    筛选、关键字、加载更早、5 秒自动刷新）与「导出诊断包」按钮。
  - **迁移前自动备份**（`internal/backup`）：启动迁移发现待执行文件时，SQLite 先用 `VACUUM INTO`
    写 `<data>/backups/pre-migrate-<UTC>.db`（保留最近 3 份）再迁移；备份失败即拒绝迁移并退出。
    MySQL/PostgreSQL 只打 WARN 提示自行 `mysqldump`/`pg_dump`。新增 CLI `backup [--out <路径>]`：
    SQLite 写手动快照（默认 `<data>/backups/manual-<UTC>.db`，不覆盖已有文件），其他引擎打印导出
    命令并以退出码 2 结束。
  - `doctor` 扩到十一项：数据目录检查含已创建的 `logs` 目录（首次启动前未建不算错），新增
    `backups` 报告最近一份迁移前备份；设置白名单与面板分组同步增加 `logs` 组。
- 验证：`gofmt` / `go build` / `go vet` / 全量 `go test`（49 包）通过；前端构建、单测（210 项）与
  `check-locales` 通过；隔离 SQLite 实例真机走通日志筛选/翻页/自动刷新、诊断包下载解压与脱敏核对、
  设置热更新、待迁移自动备份与备份失败中止启动，`doctor --json`（十一项）与 `backup` CLI 通过。
- **同日三轮（两步验证、登录设备与安全通知）**：
  - **TOTP 两步验证**（`internal/totp`、迁移 `0037_account_security.sql` 三树）：RFC 6238
    （HMAC-SHA1、6 位、30 秒、±1 步），密钥密文落库（AES-256-GCM，独立密钥盒
    `<data>/account-secrets.key` 或 `SKIN_PLUGIN_SECRET_KEY`），已用步号条件更新防同码重放；
    10 个一次性备用码（去歧义字母表，条件消费只成功一次）；5 分钟一次性登录挑战（5 次错码作废）。
    `web_sessions` 新增 `ip` / `user_agent` / `last_auth_at` 列；删除账号同步清理 TOTP/备用码/挑战行。
  - **网页流程**：`POST /api/v1/me/2fa/{setup,enable,disable,backup-codes}`、
    `POST /api/v1/me/reauth`（10 分钟重验）、`GET /api/v1/me/sessions`、`DELETE /api/v1/me/sessions/{id}`、
    `POST /api/v1/me/sessions/revoke-others`；登录拆两步（密码 → `two_factor_required` + 仅限
    `/api/v1/login/2fa` 的 5 分钟 `skin_2fa` cookie → 验证码或备用码）；`2fa:<uid>` 失败锁定与启动器
    共用同一 limiter；`/me` 追加 `totp_enabled` / `backup_codes_left`；`POST /api/v1/login/2fa`
    列入验证门开放路由。会话内的复核失败（改邮箱密码、验证码错、重验密码错）回 403 而不是 401，
    401 只留给未登录——前端把任何 401 当掉线登出，否则输错一次密码就会被踢回登录页。
  - **Yggdrasil 加性行为**（冻结 wire 零改动，契约测试零改动）：开启 2FA 的账号密码栏填
    「原密码 + 6 位验证码」直接拼接；备用码不接受；`refresh` 不受影响；`signout` 同规则；
    失败仍 403 `ForbiddenOperationException`，`errorMessage` 换本地化提示（`ui.yggTotpHint`）；
    锁定回 429 + `Retry-After`。未开启账号走原路径。`compat-matrix.md` §4 记为加性偏差。
  - **管理端 / CLI**：`DELETE /api/admin/v1/users/{id}/2fa`（审计 `user_2fa_reset`）；
    用户管理新增 2FA 列与「重置两步验证」；CLI `disable-2fa <邮箱|昵称|uid>`（审计
    `cli_disable_2fa`）；两种重置都清 TOTP + 全部备用码并写站内通知 `security.totp_reset`。
  - **前端**：登录卡两步验证（验证码/备用码切换、挑战过期回退登录）；个人资料新增「账号安全」区——
    二维码（新增 `qrcode` 依赖）+ 可复制密钥 + 确认码 + 一次性备用码、剩余数量与重生成/关闭（密码
    复核）；登录设备列表（时间/IP/UA/当前标记、单个撤销、退出其他设备）；敏感操作重验弹窗
    （`promptReauth`，供后续绑定第三方/通行密钥复用）；用户管理 2FA 列；帮助页写清启动器拼法。
  - `docs/deploy.md` 补 `account-secrets.key` 备份说明、CLI `disable-2fa` 与「两步验证与登录设备」一节。
- 验证：`gofmt` / `go build` / `go vet` / 全量 `go test`（50 包，含新增 totp、store 安全方法、
  webapi 全流程、ygg 拼接/回退/共享锁定、admin、CLI 用例）通过，既有 ygg 契约测试零改动；
  前端构建、单测（210 项）与 `check-locales` / `check-docs` / `check-a11y` 通过；隔离 SQLite 实例 +
  headless Edge 真机（`Temp/m3_accept.mjs`）走通：启用 2FA（密码 → 二维码 data URL + 32 位密钥 →
  确认 → 10 个一次性备用码）→ 设备列表逐个撤销与退出其他设备 → 两步验证登录（错码原地报错不丢
  会话、对码成功）→ 备用码登录 → Yggdrasil 密码+验证码 200、只密码/错码/备用码形状 403 中英提示、
  同码重放 403、refresh 200、signout 无码 204 不吊销 / 带码吊销 → 管理面板「重置两步验证」→
  页面关闭（密码复核）→ CLI `disable-2fa`（二次运行 nothing changed、未知用户非 0）→
  `doctor --json` 十一项；截图 `Temp/cdp-m3-*.png`。
- **同日四轮（人机验证 CAPTCHA）**：
  - **服务端校验**（`internal/captcha`）：支持 Cloudflare Turnstile、hCaptcha、reCAPTCHA v2
    （可选隐形）；向各家 siteverify 端点提交令牌（10 秒超时、form 编码；remote IP 仅在可解析为
    IP 时附带，hCaptcha 附带 sitekey），结果分 `ok` / `failed` / `unavailable`。失败即拒绝
    （fail-closed）：空令牌、超长令牌不发网络请求；超时、非 200、响应形状异常、服务商内部错误、
    本站密钥被拒（`invalid-input-secret` 等）一律 `unavailable`；`success=false`、主机名与
    `site_url` 主机名不符（本地标记 `hostname-mismatch`）均为 `failed`。
  - **接口与开关**：注册、密码登录、找回密码在解析请求体（找回密码在邮箱格式校验）之后、认证
    限流与写库之前校验 `X-Captcha-Response` 请求头：缺失 400 `captcha.required`、验证失败 403
    `captcha.failed`、服务不可用 503 `captcha.unavailable`。`/api/v1/site-config` 仅在启用时下发
    `captcha: {provider, site_key, invisible}`（不带 secret）。设置白名单新增 `captcha_provider` /
    `captcha_site_key` / `captcha_secret_key`（只写，读取只回 `set`，审计 `<redacted>`）/
    `captcha_recaptcha_invisible`，面板新增「验证码（人机验证）」组；服务商与两个密钥全填才启用，
    半填或选 none 等于关闭（默认关闭）。
  - **CSP 热更新与自测**：启用或切换服务商时自动把所需源追加到 `script-src` / `style-src` /
    `connect-src` / `frame-src`（Turnstile `challenges.cloudflare.com`；hCaptcha `hcaptcha.com`
    与 `*.hcaptcha.com`；reCAPTCHA `www.recaptcha.net` 与 `www.gstatic.com`），面板保存即生效、
    无需重启，关闭后策略逐字节恢复原样。新增 `POST /api/admin/v1/captcha/test`（走正式校验链路、
    不写审计、日志只记 provider/category/code）：设置页验证码组内嵌挂件与「测试验证码」按钮，
    返回通过/未通过及分类、错误码、服务商报告主机名。
  - **前端**：`web/src/captcha.js` 按需加载服务商脚本（按 `provider|lang` 去重、12 秒超时、失败
    清理缓存可重试）；`CaptchaWidget.vue` 显式渲染各服务商挂件（reCAPTCHA 隐形模式提交时
    `execute`），提交后 `reset()` 重新取令牌；登录/注册/找回密码三张卡接入挂件——未启用不加载任何
    第三方脚本，令牌为空时原地提示且不发请求，加载失败显示说明与重试；`api.js` 仅在取得令牌时附带
    `X-Captcha-Response`。中英文错误码（`errors.captcha.*`）、卡片与设置文案同步补齐。
  - **逃生口**：CLI `disable-captcha` 把 `captcha_provider` 置回 `none`，已保存的站点密钥与密钥
    保留，写审计 `cli_disable_captcha`（detail 记 previous）；已是关闭时打印 nothing changed 且
    不重复审计，多带参数退出码 1。`docs/deploy.md` 新增 §2.11 与命令表条目，`compat-matrix.md`
    §4 记为人机验证加性行为。
- 验证：`gofmt` / `go build` / `go vet` / 全量 `go test`（51 包，含新增 captcha、webapi 三入口
  校验顺序与限流隔离、admin 设置校验/脱敏与自测端点、CLI、CSP 追加用例）通过；前端构建、单测
  （211 项）与 `check-locales` / `check-docs` / `check-a11y` / `check-modal-chrome` /
  `check-theme-contract` 通过；隔离 SQLite 实例 + headless Edge 真机（`Temp/m4_accept.mjs`，
  Turnstile 测试密钥）走通：未启用不加载脚本且 site-config/CSP 无第三方源 → 管理 API 保存三项后
  CSP 热追加（无重启）→ 登录卡挂件出令牌、提交带 `X-Captcha-Response`、错密码 401 后挂件 reset
  再取令牌并登录成功 → 脚本被阻断时显示加载失败与重试、空令牌提示「请先完成人机验证再提交」且
  不发请求 → 注册卡 201、找回卡按已配置邮件走防枚举 200 并切到已发送态 → 缺头 400、错误密钥
  （2x）403 且不落库不耗限流（连续 403 后换回好密钥同一账号仍可登录）、坏密钥（全 0）503 →
  管理面板验证码组自测分别显示「验证通过（example.com）」与「验证未通过（failed /
  invalid-input-response）」→ CLI `disable-captcha`（二次运行 nothing changed、多带参数退出码 1，
  密钥保留、审计脱敏核对）→ 重启后 site-config/CSP/页面均无第三方源、纯密码登录恢复 →
  `doctor --json` 十一项；截图 `Temp/cdp-m4-*.png`。
- **同日五轮（第三方登录插件接口，不内置任何提供商）**：
  - **插件层**：新增权限 `login:provider` 与 manifest `login.providers`（`id` 规则
    `^[a-z0-9][a-z0-9_-]{0,31}$`、`label` 1–32 字、每插件 ≤8 个、权限与块须成对、入口必须为每个
    声明 id 调用 `skin.login.provider(id, {authorize, exchange})` 否则加载失败）；新能力
    `login.provider.v1`；`skin.net.post(url, {headers?, body?})` 扩展受控出站（body ≤64 KiB，
    头白名单 `Content-Type`/`Accept`/`Authorization`，仍走同 host 白名单、公网拨号、无重定向、
    限流与超时）；宿主调用 `authorize` 5 秒 / `exchange` 10 秒超时并统一错误语义（同 VM 串行）。
  - **存储与迁移 `0038_external_login.sql`（三树）**：`external_identities`（按
    `(plugin,provider,subject)` 唯一、按 uid 索引、邮箱/显示名/邮箱已验证快照、`last_login_at`）与
    `external_login_states`（state 哈希主键、intent/uid、加密 verifier、安全 next、过期索引）；
    state 单事务校验+删除保证单次消费；`DeleteExternalIdentity` 内在事务里判定「最后登录方式」；
    插件卸载事务删除该插件全部绑定与待处理 state 并审计删除数；`login_challenges` 与过期 state
    并入 6h janitor；删账号级联清理绑定与 state。
  - **核心流程**（`internal/webapi/external_login.go`）：`POST /api/v1/auth/external/{plugin}/{provider}/start`
    （同源校验、按 IP 限流、state 32B hex、PKCE S256、10 分钟 TTL、`skin_ext_state` HttpOnly 同站
    cookie、校验授权 URL：https 或本地 http）、`GET .../callback`（清 cookie、校验 state/cookie/
    插件/提供商、单次消费、调 `exchange`、解析身份）、`GET /api/v1/me/external-identities`、
    `DELETE /api/v1/me/external-identities/{id}`；`site-config` 增加 `external_providers`
    （仅启用且已注册的插件）。登录：已有绑定直接登录并校验封禁、`auth.login.check` guard、TOTP
    第二步（`skin_2fa` 挑战 + 303 `/login?twofa=1&next=`）；未绑定按邀请码、邮箱必填、邮箱占用
    `external.email_conflict`（绝不自动绑定）、`regs_per_ip`、`user.registration.check` 规则建
    `password_algo='none'` 的账号（昵称取可用 displayName 否则 `ext_<8hex>`，验证门开启且邮箱未
    验证时按注册路径发验证信）。绑定 `intent=link` 需会话且 10 分钟内通过密码复核，拒绝已绑他人
    （`external.bound_elsewhere`）/已绑该提供商（`external.already_bound`）；解绑最后方式 409
    `external.last_method`；成功写站内通知与审计（`external_identity_link`/`_unlink`）。失败统一
    303 `/login?ext_error=<点分错误码>`；日志只记 plugin/provider/阶段/结果/耗时，不记 query、
    code、state 或邮箱。路由闸：`/api/v1/auth/external/` 走前缀放行，`/api/v1/me/external-identities*`
    在门内；15 个新错误码与通知 kind 双语文案。
  - **前端**：登录/注册卡按 `site-config.external_providers` 渲染第三方登录按钮
    （`ExternalAuthButtons.vue`，点击 start 后整页跳授权地址）；登录卡读取 `?ext_error=`（错误码
    词典兜底）与 `?twofa=1`（进入两步验证步骤）并清理查询串；个人资料新增「第三方账号」区——列出
    已绑（label/邮箱/时间）、解绑（确认框，最后方式 409 文案就地显示）、可用提供商的「绑定」按钮
    （遇 `auth.reauth_required` 先弹密码复核再重试），`?ext=linked` 显示成功并清查询串。
  - **文档**：`plugin-spec.md` 新增 §10.6「第三方登录 Provider」、权限表/能力表/§10.4 POST 与
    §13 提示词更新；`compat-matrix.md` §4 记加性行为。
- **同日六轮（通行密钥 Passkey / WebAuthn）**：
  - **迁移 `0039_passkeys.sql`（三树）与存储**：`user_passkeys`（uid、credential_id 唯一、完整
    `webauthn.Credential` JSON、sign_count、aaguid、名称、transports、backup_eligible/state、
    created_at/last_used_at）与 `passkey_ceremonies`（token_hash 主键、uid、kind、session_json、
    expires_at，过期索引）；`DeletePasskey` 事务内判定最后登录方式（无密码且无其它通行密钥/第三方
    绑定拒删 409）；`DeleteExternalIdentity` 并入通行密钥计数；`DeleteUser`、
    `DeletePasskeysByUser` 清凭据与 ceremony；`AdminUsers` 返回 `passkeyCount`；6h janitor 清理过期
    ceremony。
  - **依赖与配置**：引入 `github.com/go-webauthn/webauthn v0.18.2`；新增设置 `passkey_enabled`
    （安全与限流组，默认关，保存即生效，写入时校验站点地址：https 或 http://localhost，拒绝 IP）；
    `internal/siteurl.PasskeyOrigin` 从生效站点地址推导 RP ID 与 origin，`/api/v1/site-config`
    下发 `passkey_enabled`；6 个新错误码（`passkey.disabled` / `verification_failed` /
    `last_method` / `not_found` / `duplicate` / `site_unsupported`）。
  - **Web API**（`internal/webapi/passkeys.go`）：`GET /api/v1/me/passkeys`、
    `POST /api/v1/me/passkeys/register/begin|finish`（需 10 分钟密码复核；resident key required、
    attestation none、UV preferred、exclude 已有凭据；`skin_pk` cookie 绑定 5 分钟单次 ceremony；
    重复凭据 409）、`PATCH /api/v1/me/passkeys/{id}`、`DELETE /api/v1/me/passkeys/{id}`（最后方式
    409；成功写通知与审计 `passkey_register` / `passkey_delete`）；`POST /api/v1/login/passkey/begin|finish`
    （匿名 discoverable 登录，登录门前缀放行，同源校验，IP 滑动窗口 + 失败锁定；签名计数不前进按克隆
    拒绝并审计 `passkey_clone_detected`；成功后更新计数/backup_state/凭据 JSON/`last_used_at`，走共享
    `finishLogin` 尾——封禁检查、`auth.login.check` guard、会话与日志，**跳过 TOTP**）。新通知 kind
    `security.passkey_added` / `passkey_removed` / `passkeys_reset`。
  - **管理面**：`DELETE /api/admin/v1/users/{id}/passkeys`（沿用内联守卫，清空全部凭据与 ceremony，
    有删除时写通知与审计 `user_passkeys_reset`）；设置写入校验 `passkey.site_unsupported`。
  - **前端**：新增 `web/src/webauthn.js`（base64url ↔ ArrayBuffer、选项解码与 attestation/assertion
    序列化、`createPasskey`/`getPasskey`）；`api.js` 增加 7 个方法；登录卡在启用且浏览器支持时显示
    「使用通行密钥登录」；个人资料新增「通行密钥」区（`PasskeySection.vue`：列表、添加（遇
    `auth.reauth_required` 先弹密码复核）、重命名、删除）；用户管理新增通行密钥列与「重置通行密钥」
    按钮；设置页 `passkey_enabled` 开关；中英双语文案。
  - **文档**：`deploy.md` 新增 §2.12 通行密钥（前置条件、改域名失效、跳过 TOTP、管理逃生口、反代
    排障）；`compat-matrix.md` §4 记加性功能；`launcher-api.md` 说明不影响启动器流程。
- **同日七轮（SearchAction 与 `?q=` 对齐、IndexNow 提交台账与重试）**：
  - **SearchAction 与 `?q=` 归一化**：`seo.PageMeta` 新增 `Query`（只收录白名单 `q`，已编码值），canonical
    追加 `?q=…` 后再按语言追加 `&hl=`；JSON-LD `WebSite.potentialAction.target` 同步携当前语言的 `hl`，
    把 `{search_term_string}` 换成搜索词后与 canonical 完全一致；`skinlib_ssr.go` 把 `q` 写入 `pm.Query`，
    hreflang / x-default 保留同一查询。前端新增 `skinlibQuery.js`，`SkinlibPage` 启动时从
    `location.search` 读取 `q` 初始化搜索框并查询。
  - **匿名深链修复**：验收发现匿名访客打开公开的 `/skinlib?q=…` 时，启动阶段 `/api/v1/me` 的 401 被当成
    「会话失效」，壳被重置到 `/` 登录卡。`useSession.readMeResult` 改为仅在确有登录用户时才通知壳
    （匿名 401 只是「未登录」），`/skinlib`、`/help` 等公开深链与地址栏得以保留。
  - **IndexNow 提交台账与重试**：迁移 `0040_indexnow_submissions.sql`（三树，`url_hash` 唯一、
    `(status, next_attempt_at)` 索引）；`internal/store/indexnow.go` 提供 upsert 去重入账、到期批次、
    成功/失败标记、分页列表与三态计数、失败行重排、90 天前已接受行清理。`internal/indexnow` 保持纯客户端
    并新增 `SubmitResults`（逐批返回状态/错误），新增 `scheduler.go`：`Dispatcher` 以「先落账再即时尝试」
    服务事件推送与手动推送，失败按 1m → 5m → 30m → 2h → 6h 退避、5 次终态，开关关闭时不写账不发送；
    `main.go` 每 90 秒取到期记录重试（仅启用且密钥合法时），优雅退出用独立 ctx 取消；6h 清理任务同步删除
    90 天前 `ok` 行。管理 API 新增 `GET /api/admin/v1/indexnow/submissions?status=&page=&pageSize=` 与
    `POST /api/admin/v1/indexnow/retry-failed`（仅管理员网页会话；重排后写审计 `indexnow_retry_failed` 并
    触发后台重试）；管理端事件推送 URL 改用 `seo.XDefaultLocaleURL` 与 canonical 对齐。面板「站点设置 →
    搜索引擎收录」组新增计数（已接受/待提交/失败）、「重试失败记录」按钮与最近 10 条记录（状态徽章、URL、
    尝试次数、HTTP、下次重试或更新时间、错误）；中英双语文案补齐。
  - **依赖巡检**：`.github/dependabot.yml` 为 docs 的 `mermaid` 主版本升级加 ignore（与 `docs/build.md`
    不引入 Mermaid 12 的决定一致）。
  - **真机验收（隔离 SQLite）**：匿名带 `?q=` 打开皮肤库即显示搜索词并只列出匹配项，无结果时显示空态；
    SSR 头 canonical 保留 `q` 与 `hl`、JSON-LD 目标携同语言 `hl`；管理员设置页展示三态计数与最近 3 条
    种子记录、「重试失败记录」按钮可用（重试发送由假 httptest 端点 Go 测试覆盖，真机不点击以免外发请求）。
- 验证：`gofmt` / `go build` / `go vet` / 全量 `go test`（51 包，含 store 通行密钥 CRUD/最后方式
  守卫/并发 ceremony、webapi 用 ES256 虚拟认证器（attestation none）跑通登记/管理/登录/错挑战/
  错签名/重复凭据/克隆拒绝/封禁/guard/限流/站点地址门、adminapi 重置与设置校验、siteurl 推导、
  IndexNow 台账/调度器（假 httptest 端点：成功、部分失败、退避至终态、重试后成功、关闭不写账不发送）
  与管理端列表/重试审计、SearchAction 与 canonical `?q=` 对齐及皮肤库 SSR 搜索查询；
  另含新出站 POST 策略、插件 provider 清单/注册/超时/卸载清理、webapi 用真实 JS provider 插件跑通
  全部回调场景与日志脱敏、路由闸前缀豁免）通过；前端构建、单测（223 项，含 `?q=` 解析与匿名 401
  不通知壳）与 `check-locales` / `check-docs` / `check-a11y` / `check-modal-chrome` /
  `check-theme-contract` 通过。

## 2026-12-06 · IndexNow 提交 URL 与 canonical 对齐

- 问题：SSR 页面与 sitemap 的 canonical 都钉在 `?hl=` 变体（裸 URL 的语言由 cookie/Header
  协商），但 IndexNow 的事件推送与「立即推送现有公开页面」提交的是裸 URL。Bing 实测：裸 URL
  抓取成功后按其 canonical 判为「替代版本」不予索引——通知触发的抓取没有落到可收录的规范
  URL 上，IndexNow 的价值被抵消。
- 修复：两处 URL 构建改用 `seo.XDefaultLocaleURL`，提交与 sitemap 一致的 x-default
  （`?hl=zh-CN`）规范变体：首页、`/skinlib`、各详情页。测试同步钉住新形态。
- 验证：`go build` / `go vet` / 全量 `go test` 通过；线上效果待发布后在 Bing URL 检查复测。

## 2026-12-04 · v0.7.0 发布：设置页重排与服主上手

- 版本号翻至 0.7.0。本版三件事：管理面板设置页分组重排与人话文案、服务器接入的服主上手引导与
  文档重写、v0.6.0 以来全量复核修复批（安全/数据/前端明细见同日条目）。
- **设置页**：44 个设置项按 10 组重排（站点基础 → 注册与验证 → 邮件 → 角色与材质 → 安全与限流 →
  Yggdrasil → OIDC → 服务器接入 → Union → 搜索引擎收录），前后端顺序由白名单顺序测试锁定。
  IndexNow 开关独立成组，组内紧跟「立即推送现有公开页面」按钮（关闭时隐藏），不再隔着整页分组。
  每行改为三层：加粗短标题、弱化原始键名、独立一行的说明文字；说明不再重复「（立即生效）/
  （重启后生效）」，重启标记改行内小字徽章；窄屏（≤720px）说明折叠为「?」按钮展开，带
  `aria-expanded`/`aria-controls`。44×2 条中英文文案全部重写为面向站长/服主的口语化表达。
- **服务器接入**：`/servers` 门户顶部新增「三步让服务器接入本站」折叠引导；帮助中心新增
  「我是服主：怎么让服务器接入本站」条目；重点文案改写并明确 URL 密钥与 Bearer 代理的取舍。
  文档 `server-access.md` 重写：这是什么、5 分钟上手（authlib-injector + `online-mode=false`）、
  判定顺序、默认值与配额表、排错表，新增接入拓扑、进服验证时序、租户生命周期三张图；修正旧文
  「启动器填按服地址」的主客混淆——启动器仍登全局面，按服地址配在游戏服务器的 authlib-injector。
- 验证：本地 go build/vet/test、web 全量单测、check-locales/check-docs/check-a11y、
  e2e-serveraccess、docs 构建与三图渲染均通过。

## 2026-12-04 · 面板手动推送 IndexNow（存量公开页面）

- 此前 IndexNow 只在材质生命周期事件时推送，开启开关本身不提交任何存量页面——首次开启、换域名、
  长期未更新后补推都没有入口。设置页新增「立即推送现有公开页面」：把首页、`/skinlib` 与最多 5000
  个公开材质详情页（与 sitemap 同源）按每批 1000 条一次性提交给搜索引擎。
- 端点是会话专属的管理 API（机器 token 拒绝，审计必须有 actor）；开关关闭或密钥非法时按钮端返回
  409 并给出「未生效」文案，已有推送在跑时再点返回 409「进行中」，不发第二批请求。
- 结果如实回报：成功显示提交页数与批次数；部分失败显示失败批数与首个 HTTP 状态，传输层失败显示
  「网络或超时」；审计记 `indexnow_manual_push`（URL 数 / 批次 / 接受 / 失败）。
- 验证：`go test ./internal/indexnow/ ./internal/i18n/ ./internal/adminapi/ ./internal/webapi/` 全绿；
  前端 `npm test`（205 通过）与 `npm run build` 通过；`check-locales` / `check-docs` 通过。

## 2026-12-03 · 收录信号收尾：docs sitemap 与 hreflang x-default

- docs 站 sitemap 不再收录 `/404`（构建期排除），并为每页补 `<lastmod>`：取 VitePress `lastUpdated`
  的 git 逐页时间，取不到的页省略——不拿构建时间冒充新鲜度。
- 皮肤站 hreflang：`x-default` 从裸 URL 改指默认语言版 `?hl=zh-CN`。裸 URL 的 canonical 是语言
  协商后的 `?hl=` 形式，而 hreflang 目标必须自身 canonical；站点 sitemap 的 x-default 同步。
- 验证：`go test ./internal/seo/ ./internal/webapi/ ./internal/publicapi/` 全绿；docs 本地构建
  sitemap 93 条、`/404` 0 条、lastmod 93 条。
- **同日二轮（边缘缓存）**：`/sitemap.xml`、`/robots.txt` 此前无缓存头，CF 每次爬虫请求都回源、
  sitemap 还要现查库重建；现补 `max-age` 与 `stale-while-revalidate=86400`，`/llms.txt` 同步加 SWR，
  IndexNow 校验文件缓存 1 天。新增 `cache_headers_test.go` 钉住 robots/llms 行为与 sitemap 源码头。
- **同日三轮（管理面板设置分组）**：Union 总开关在 Union 关闭时不再被挪进「安全与限流」——行文案
  去掉「Union 联盟」前缀后它一度成了无上下文的「模块总开关」；现在始终留在「Union 联盟」分组下。
  服务器接入开关从 Union 分组独立为「服务器接入」分组（后端 group 标记改 `serveraccess`，前端补
  分组顺序与中英文标题），不再出现「Union 联盟」标题下只挂服务器接入开关的错位。
- **同日四轮（用户 dock 重做，azure-glass 4.0.6）**：dock 的分组盒不再参与排布（`display:contents`），
  条目按自然流换行，不再出现「组内换行撑满整行、下一组被迫另起」的空档；dock 内隐藏分组小标题与
  重复的账号卡（顶栏常驻昵称/退出），管理入口用自动外边距钉在行尾。1084 宽实测单行容纳全部条目。
  主题仓出 4.0.6，签名与 registry 由 CI 产出。
- **同日五轮（布尔开关对齐）**：`indexnow_enabled` 与 `union_resolve_names` 在 API 侧按布尔归一化，
  面板却漏在 `boolKeys` 之外回退成文本框；补进复选框集合。API 的布尔键抽成 `boolSettingKeys`
  单一清单，新增双向接线测试（面板键集 ⇄ API 键集）防再漂移。
- **同日六轮（v0.6.0 以来全量复核）**：对 `v0.6.0..HEAD`（183 提交）做分面审查并按证据修复确认缺陷。
  安全与数据面：封禁吊销补齐 OIDC 设备授权与待处理授权请求（封禁前批准的设备码曾可继续兑换新令牌）；
  服务器接入保留期改用 `AddDate`，百万天级配置不再让 Duration 溢出成未来截止而清空全部进服事件；
  owner 侧封禁/凭据时间戳改为 null 或 RFC3339（此前 `sql.NullTime` 结构体直出，前端显示 `[object Object]`）；
  删除宽限期内 `/tenants/me` 改走 lifecycle 会员，门户保留导出入口；服主吊销凭据与审计同事务并去掉
  无租户兜底；URL-secret 与 Header 两个验证入口共用一个并发/熔断实例。平台与协议面：HTTP 指标方法标签
  收敛固定集合；版本段溢出按解析错误处理；`SKIN_*_ENABLED` 与面板同口径接受 `1/0、true/false、on/off、yes/no`
  （IndexNow 不再忽略 `1`）；设备码两个面板旋钮拒收非正整数；管理端下架/删除材质也触发 IndexNow；
  落地页加 `private` + `Vary: Cookie`；日志迁移残句修正；zip 保留名按首个点判断（`com1.tar.gz`）；
  outbound 用户主机路径拒绝 `..;` 矩阵参数。前端：传输层错误携带会话纪元，迟到 401 不再注销新账号；
  邮箱验证成功后重读 `/me` 解开挡板；上传私密提示按提交时意图；举报/纹理卡/管理衣柜补序号与卸载清理；
  联盟解绑/重映射补卸载守卫。ygg 与 union wire 冻结区仅日志/注释改动，无信封与字段变化。

## 2026-11-26 · 服务器接入安全与体验修复

- 服务器接入控制面统一服务端分页：服主默认 50/最大 200 并返回 `total`、`page`、`size` 与服务器 `quotaUsed`，平台默认 20/最大 200；补齐邀请接受卡片、viewer 玩家查询 403、owner/平台精确且不 trim 的租户名称删除确认，以及模块开关读取失败/空值/非法值的 fail-closed 行为。
- 浏览器管理面改为纯会话传输，无 Cookie 机器令牌 API 保持独立；Cookie 写请求共用 Origin/Fetch Metadata 门禁，并明确机器令牌、按服验证与 OIDC 协议端点例外。平台搜索、紧急操作审计与 owner 稀疏更新按实现契约同步。
- 签名 ZIP 增加条目数、名称、单条目、解压总量、压缩比与元数据读取上限；扩展隔离 SQLite HTTP E2E 的邀请、权限、201 行分页/配额、导出隔离和精确名称删除矩阵，并明确不覆盖真实 Minecraft/authlib-injector 与外部数据库。

验证：Go build/vet/unit、SQLite integration、前端 test/build、Node 22 文档 audit/build、check-docs、主题/弹窗/可达性/诊断模型静态闸与隔离 Server Access E2E 均在对应本地快照通过；本条只记录该本地验证范围。

## 2026-11-25 · 平台原子创建租户与首位 owner

- 服务器接入平台视图新增最小创建表单：网页超管填写名称、服务器配额与 owner UID，即可在同一事务中建立租户和首位 owner，沿用单 active membership 约束；任何失败回滚，不接受客户端指定租户 id。
- 新增仅同源网页超管会话可用的 `POST /api/admin/v1/serveraccess/tenants`，严格校验三字段、返回租户与 owner 并记录 `serveraccess_tenant_create` 审计；前端补齐提交中、错误、成功与租户/审计刷新状态，中英文文案同步。

验证：store/API/前端红绿测试、SQLite integration、Go 全量 test/vet/build 与覆盖率、前端 32 项测试与构建、locales/a11y/theme/modal/docs 闸及文档站构建通过；外库与真实 MC 矩阵在同日第三轮补跑。

**同日 2 轮（服务器接入全分支审查修复）**

- 旧全局 `hasJoined`/profile 只在确证本地未命中时回源，玩家查询、join 查询、签名与数据库故障不再被官方身份覆盖；标准 OIDC `userinfo` 与 Yggdrasil join 客户端 allowlist 分离，合法非 shared client 不再被误拒。
- 删除宽限期内 owner/admin 仍可导出，viewer 仍拒绝；成员邀请必须先验证邮箱。平台紧急状态、配额、fallback、吊销和删除改为与审计原子提交，审计失败整笔回滚。
- `VerifyBurst` 真正按秒执行原子准入，分钟/秒配额窗口由保留 worker 分批清理；平台 fallback 的界面初值与运行时默认统一为关闭。E2E 改用临时回环端口、白名单环境、有界失败日志与退出后清理。

**同日 3 轮（真实 MC 与多引擎验收）**

- 按服 API root 补上 authlib-injector 启动所需的元数据，复用全局 `meta`、`skinDomains` 与签名公钥；有无末尾斜杠均可直连，无效、过期、吊销、Header 模式或模块关闭统一 404，E2E 同时钉住 API-location 与无重定向行为。
- PostgreSQL 集成夹具改为按外键依赖顺序删表、删表失败立即终止、MySQL 外键开关限定在独立连接；raw fixture SQL 走方言层，并补 dry-run 行内容、超管提升与私有材质可见性回归。

验证：真实 Minecraft 1.21 + authlib-injector 1.2.7 白名单进服/未白名单拒绝通过；SQLite、MySQL 8.0/5.7、MariaDB 11.4/10.11、PostgreSQL 16 全套 integration 与 Go race detector 通过；Go 全量 test/vet/build、前端 32 测试与构建、E2E、三个真实主题包扫描及 docs/a11y/theme/modal/locales/diag-model/VitePress 全绿。未操作生产、未 push。

## 2026-11-24 · 可选服务器接入模块（同轮）

- 新增默认关闭、可热切换的 `serveraccess` 模块：租户/成员/邀请、按服服务器/策略/白名单/封禁/凭据控制面，独立 `/servers` 服主门户与仅网页超管可用的平台状态/配额/紧急管理；store 强制租户 scope，viewer 只读，关闭时模块 API 统一 404，旧 Yggdrasil wire 不变。
- 新增 URL secret 与 Bearer Header 两种按服 `hasJoined`：256 位 secret 只展示一次、仅存 SHA-256 摘要，支持 24 小时重叠轮换与立即吊销；按状态、封禁、UID 白名单、配额/并发、本地 session、官方 fallback 顺序决策，拒绝/未命中/故障保持空 204，无效/吊销/过期统一 404。
- 新增按服进服事件与原子配额、脱敏 owner 时间线、可选免数据库 `verify-proxy`、按服 fallback 并发/熔断与事件保留 worker；日志和指标不记录 secret、原始 URL、query、body 或玩家身份，Header 模式仍只证明持有凭据，attested 未实现。
- 新增字段白名单租户 JSON 导出与有界 413；owner 删除请求在一个事务内暂停全部服务器、吊销全部凭据并固定 7 天默认宽限期，平台超管到期才级联删除 `sa_*`，全局用户、玩家和纹理保留。
- 服主导出/输入租户名称确认删除、平台请求/截止时间与到期删除门禁已接入真实 API；补齐产品/部署/兼容文档、安全指标标签与告警示例、三引擎备份恢复 runbook，并执行 SQLite 关闭-复制-恢复-重开演练，核验 deleting/suspended/revoked 与策略数据存活。

验证：红绿 UI/API/恢复测试、SQLite 真文件恢复、Go 全量 test/vet/build、前端构建、locales/a11y/theme/modal/docs 闸与文档站构建通过；MySQL/PostgreSQL 恢复 runbook 一并提供。

## 2026-11-22 · README 动图、面板自检卖点入表与 35 秒宣传片

宣传素材这一轮换了个出发点：先归纳「服主为什么会换」，再决定拍什么，而不是先看手上有什么素材。

- README 主图与三张功能卡全部改成动图（GIF，1920×1080 帧源出，主图 960×540 / 卡片 400×300），
  每处用 `<picture>` 在 `prefers-reduced-motion: reduce` 下回落到该动画自己的静帧。
- 三张卡片换成三个「bs 做不到或要额外部署」的点：**面板部署自检**（八项四态 + 修复话术 + 测试邮件）、
  **违规处置引用清点**（仍有引用就拦下来，改为下架留证）、**拖拽上传换肤**（本地预览 + 服务端渲染）。
- 对照表补一行「站半坏不坏没人告诉你」，把内置部署自检这个卖点写进 README；
  同时把「封禁换个名字就复活」一行的 bs 侧措辞收紧：裸站只在站内登录拒绝，进服面要靠 Yggdrasil 插件补——
  装了该插件的形态也拦 authenticate，不能写成「完全拦不住」。
- 迁移素材改成终端窗口形态。迁移预演只有 CLI、没有 Web 界面，上一轮把它画成产品表格是不诚实的；
  现在画面里的 `== import report ==` 与逐表 `selected/inserted/skipped` 形状直接取自 `printImportReport`。
- 新增 35 秒无声宣传片 `docs/public/promo/skinnexus-tour.mp4`（1920×1080/20fps，935 KB），
  文档站首页嵌 `<video>`；字幕已烧录，无音轨，配乐与配音留给后续人工步骤。
- Mojang 兜底静态卡撤下（该卖点仍在对照表里有一行），登录近景与迁移表格两张 PNG 一并退役。

## 2026-11-21 · README 视觉素材与 og:image

README 此前只有文字与徽章、缺视觉主图，文档站 og:image 一直留空（config 注释「品牌视觉素材留站长定」），
本轮用 stageshow 产出的实拍素材补齐两者。

- README 双语接入主图（登录直进服场景，1000×480）与三张特性卡（外置登录近景 / 迁移报告 / Mojang 兜底，
  各 400×300），落 `docs/assets/`，八条 alt 中英各一套、全部描述性非空。
- 对照表补两行（中英行集一致、保持三列）：账号级封禁（站内与 Yggdrasil 进服都拒，改名不复活）；
  Mojang 兜底默认开。bs 格按源码取证填写——`RejectBannedUser` 按 `users.permission` 拒绝站内登录，
  故写「站内登录按账号拒绝」而非「—」；皮肤兜底经查 bs 核心与 blessing-skin-plugins 均无
  sessionserver 查询，才写「—」。
- `README.zh.md` 首句补中文长尾词（我的世界皮肤站 / 外置登录 / Yggdrasil / 免 /login / blessing 迁移）。
- 文档站 og:image 上线：`docs/public/og-image.png`（1200×630），config 全站注入
  og:image / width / height + twitter:image，twitter:card 升 `summary_large_image`；
  同图就位 `web/public/og-image.png`（主站面板 `seo_og_image` 指向即生效）。

验证：check-docs（19 文件 / 53 环境变量双向）+ check-a11y + theme-contract + modal-chrome +
diag-model 12/12 + check-locales（126 码×2）全绿；VitePress 构建无死链，dist 含 og-image.png
与 summary_large_image；gh api markdown 渲染 README：12 张 img 全带 alt、5 个本地资源引用齐全；
五张素材经 stageshow film 静拍全部 no-issues-detected。

## 2026-11-19 · 文档状态对账（手册基线纠偏）

站长提出「不许出现文档说没实现、其实已实现」。全仓 100 篇 md 里的状态类断言（未实现 / 尚未 /
不支持 / 已知限制）逐条回代码取证，改 11 处。

- **反向错误（说没做、其实做了）**：玩家上限早已在建角时强制（`internal/account/players.go`
  超限回 `player.limit`），手册与 `store/web.go` 的注释都还写着「never enforced」；面板「联盟」页的
  健康状态与 HTML/JSON 诊断导出、访问日志明细的首次展开拉取，管理面板篇与审计篇仍列为「尚未」。
- **正向错误（写了、其实没有）**：监控篇把「邮件队列积压」列为关键指标（发信是同步 SMTP，没有队列），
  又说指标要靠「自行增加 metrics exporter」——零依赖 `GET /metrics` 已内置、`SKIN_METRICS` 默认关
  （关闭时回 404），`/healthz` 也早回 `version` 与 `uptime_seconds`；`deploy.md` 一处把面板的 CDN
  开关写成 `SKIN_CDN_*` 环境变量（该前缀不存在）。
- **会烧人的描述**：手册把 `SKIN_MOJANG_FALLBACK` 写成「Mojang 回源地址」并给了 URL 示例——它其实是
  布尔，照手册填 URL 等于把正版兜底关掉；`SKIN_PLUGIN_SECRET_KEY` 写成「插件签名密钥」（实为插件私密
  配置的 AES-256-GCM 主密钥，需一并备份）。两键按 `deploy.md` 真源改写，并补上手册缺的 `SKIN_METRICS`
  与 IndexNow 两键。
- **口径与自相矛盾**：手册基线声明由「快照 2026-11-15」改成实际钉住的 `797ae1a`（v0.6.0 / 11-12）并
  声明基线后能力以本文件为准；事件总线「不支持取消」加限定（通用事件不可取消，任务步内可检查
  `skin.jobs.cancelRequested`）；迁移编号「五位前缀」改四位；站点设置把 CSP 两键移出「面板键」表
  （env-only、非法值启动即失败），并标明该表只覆盖 43 个面板键中最常调整的 15 项。
- **范围口径**：`migrate` CLI 的 `preflight`/`uuid`/`import` 分工、任务队列能力、插件/JWKS 契约与面板操作范围按当前实现记录；兼容矩阵只把刻意不复刻或超出范围的能力标为 ➖。

- **依赖（dependabot #17 / #18，minor+patch 政策内）**：`pgx 5.12.0→5.13.0`（修畸形服务端响应在 `Rows.Values`
  的 panic 与连接失败后的不安全重试）、`zitadel/oidc 3.51.17→3.52.0`、`x/crypto 0.58.0→0.59.0`、
  `modernc.org/sqlite 1.61.1→1.62.0`；前端 `vue-i18n 11.4.18→11.4.19`（`sanitizeTranslatedHtml` 安全修复）、
  `vite 8.3.6→8.3.8`、`@vitejs/plugin-vue 6.0.10→6.0.11`。vue-i18n 那条改的是翻译串里 HTML 的净化规则，
  本站 `v-html` 只用于品牌 SVG 与图标、不渲染词条，行为面不受影响。

验证：check-docs（19 文件 / 53 环境变量双向）+ check-a11y + gofmt/vet/build 全绿，VitePress 92 页
构建无死链；合并两 PR 后复跑 `go build`/`vet`/`go test -count=1`（全绿）+ SQLite 真库集成腿 +
`npm ci`（0 vulnerabilities）与 `npm run build` 全绿，五道自写闸（locales/a11y/modal-chrome/
theme-contract/docs）逐条绿。

## 2026-11-16 · 品牌图 alt 补描述性文本

必应站长工具报「img 缺 alt」。逐面实抓排查：可爬渲染面（首页/皮肤库/材质页/SPA 壳）没有缺 alt
属性的图，被报的是两处空 alt 品牌图——必应把 `alt=""` 当缺 alt 计。

- **修复**：SPA 壳启动占位的 logo（`web/index.html`）与材质页顶栏站点角标（`texturepage.go`）
  空 alt 改为描述性文本（产品名 / 站点名）；材质预览图等真装饰缩略图维持 `alt=""`（WCAG 正解）。
- **闸补漏**：`check-a11y.mjs` 此前只扫 `.vue`/`.go`，`web/index.html` 恰好在盲区——纳入扫描，
  并新增「favicon.svg 品牌图禁空 alt」规则（变异取证：回退 alt 即红且点名文件）。

## 2026-11-15 · UI 打磨轮与文档站建设

站长验收标注驱动的 UI 打磨（8 片）+ 查漏补缺 + 推广基建 + 文档站建设，同日 13 轮。

- **UI 打磨轮**：/user/apps 裸 404 根治（OIDC 未开时路由不挂载，site-config 增 `oidc_enabled`
  能力位按能力收放）；玩家侧列表去指纹 + 类型/模型标签本地化；上传表单拖放区合一 + 模型判定三态
  （二次精修换「皮肤|披风」分段按钮）；个人资料徽章化、admin 衣柜同级 chrome、举报/编辑弹窗套 SPA
  表单语言；全站清扫（横滚护栏、状态徽章、♥ 线性图标）；`/skinlib` 登录态双份闪修复。

**同日二至五轮（晴空琉璃 4.0.x 与宿主视觉）**：明暗刷新反色真因 = Cloudflare Rocket Loader 把主题
JS 推迟到首绘后执行，主题/自定义 JS 标签豁免改写（`36b7704`）；晴空琉璃 3.3→4.0「薄光」动效层
（reduced-motion 全静、高频面零循环）→ 4.0.1 色带分割（径向层裁断改渐融化）→ 4.0.2 导航窄屏重做
（菜单抽屉）→ 4.0.3 启动占位与加载屏同貌 → 4.0.4 按钮四款同盒（宿主 `415e275`）。演示站「修复不生效」
真因 = CDN 忽略查询字符串破防缓存键，治本为主题资源 URL 版本进路径（`9c4bfb7`）。

**同日六轮（查漏补缺）**：外部审查 4 条发现全修——插件桥 request() 点段逃逸改「解析后 pathname
必须留在插件前缀下」断言（`b21c9fc`，高危）；令牌吊销失败静默吞错 ×4 补审计留痕（`a7eeae4`）；
clientToken 比较改常量时间（`ef5bc97`）。新功能 **IndexNow 收录通知**（`43278b8`，默认关 + 面板
开关 + 密钥校验文件，事件批量提交 ≤10/批，env 同批改齐代码/compose/变量表三处）。

**同日七轮（推广基建）**：README 英文转主 + 长尾词与 topics（`69b27e9`/`c9893ba`/`a8765f3`）；
迁移演示夹具 `demo/legacy` 全虚构老站数据、preflight→import 全流程实测（`3b604b6`）；文档站上线
GitHub Pages（`ee4d429`）；竞品分析补录 chrly / HRPAuth / PigeonSkin 三家（`bfff63b`）。

**同日八轮（wiki 关停，手册迁入）**：知识手册 80 篇整册迁入 `docs/handbook/`（`6fbc9b1`），
GitHub wiki 关闭，文档单一真源 = 仓库 `docs/`。

**同日九轮（文档站迁 VitePress + Cloudflare Pages）**：SSG 拍板 VitePress（`5f15feb`）——Pagefind
中文搜索、mermaid、sitemap、llms.txt（AI 答案引擎入口）；正式域 docs.skin.yimingzhanshen.cn
（CF 管 TLS）。

**同日十轮（首页介绍页 + 修插值吞页）**：首页改 home 布局（hero + 六特性 + 文档导航）；正文
双花括号插值序列被 Vue 编译层当插值、整页正文静默丢失的根因修复（v-pre 包裹）+「空页即红」闸
（`79d8ad5`）。

**同日十一轮（九篇文档人读化重排）**：导读 + 章节导航表 + 深水折叠 + 表格瘦身，事实一条不删
（`b9fda16`）。

**同日十二轮（截图缺陷 + SEO 快赢 + 本文重排）**：migration checklist 代码围栏被解析成缩进代码块
的渲染缺陷修复（`e28074a`）；11 篇逐页 meta description、titleTemplate、lastUpdated、editLink
（`4ee1289`）；本文按格式规范全文重排。

## 2026-11-13 – 11-14 · v0.7.0 开发周期（W0–W7）

46 提交、八波推进（技术债清查 → 可观测/结构闸 → 功能/重构 → 视觉翻修 → 收尾）。

1. **技术债清查**：OIDC 错误分层（真 DB 错返 500 不再吞成 unauthorized_client）、认证服务器 URL
   归一化、三引擎版本谓词统一到 plugin/semver 单一真源、版本号一致性闸。
2. **可观测**：零依赖 `/metrics`（HTTP/队列/上传/Ygg 验签计数）+ healthz 版本与 uptime；
   slog 结构化日志迁移（4 批消裸 log）+ 裸 log 闸常驻 CI 防回潮。
3. **结构闸**：adminapi 注册即认证闸；settingsWhitelist 与错误码目录双向接线闸。
4. **前端重构**：抽 useSession/useGoto/useSiteConfig、认证五卡组件化、App.vue 拆壳层与路由，
   provide 键名冻结为四个。
5. **功能**：我的举报跟踪页（只看本人 + 分页）、admin 衣柜管理（改名/移除）、设备码有效期与
   轮询间隔面板可配（即存即生效）。
6. **视觉翻修**：theme-color 按有效 `--bg` 服务端计算、12 位等宽哈希铭牌贯穿三面、落地页首屏精选
   上场景板 + 文案去通用化、脱格值收进 4px 栅格并立栅格闸、管理面板密度统一、零依赖 check-a11y
   闸（th scope/table caption/img alt）接进 CI、默认 + 晴空琉璃双主题真机验证。
7. **收尾**：W7、登录态 `/skinlib` 双份闪修复、授权管理页 404 收口（OIDC 能力门控，G6 同批）；
   UI 打磨轮前两片（上传表单排版、玩家列表去指纹）同批落地并入 11-15 轮次。

工程健康：全闸绿（gofmt/vet/test + check-locales/docs/modal-chrome/theme-contract/a11y + web build）；
每片先红后绿 + 变异复证。发版门槛（演示站真机验收后打 tag）由站长拍板。

## 2026-11-12 · v0.6.0 发布

自 v0.5.0（11-01）以来 234 个提交的汇总发布。镜像 `ghcr.io/yimingzhanshen/skin-nexus:sha-<发版提交>`
（`:latest` 同指）；升级前备份数据卷与数据库。十组主线：安全与信任边界（私有渲染泄露、安装抢注
改一次性令牌、分页溢出与 LIKE 转义、令牌只存摘要、空摘要登录洞）；邮箱验证闭环（单次链接令牌 →
点击消费防预取、三封信双语 + HTML 副本、SPF/DMARC 自检，**验证门从只拦进服扩成注册必填 + 网页
身份操作 + 插件会话档同拦**）；四引擎与数据完整性；上手门槛（弹窗体系、穿到角色闭环、帮助中心、
管理面板真实 URL）；双语与 SEO/GEO（webi18n、两种语言两种 URL、hreflang）；插件与主题（市场、
init 幂等、任务取消感知）；Union 对齐（改名/自删通告 hub、SL 徽章、站名服务端读、CORS/HSTS 取证）；
可观测与运维（部署自检、≤24h 诊断模式、落地页统计缓存）；工程门禁与供应链（dependabot、CodeQL
清零、alpine 3.24）；视觉（默认主题 v3.3、晴空琉璃 3.3.0）。

**升级提示**：`require_verification` 覆盖面变了——开门前先看部署自检「邮箱验证门」行的未验证账号数
（blessing 迁入账号基本未验证，一键开门会全站落在验证引导屏）；管理面板新地址 `/admin/<tab>`。

同日站长标注三件：精选标题压邻卡（宿主 `max-width: 100%` 修复）；首页撤下说明书式事实块（真源在
契约文档）；CSP 放行站长第三方统计（`SKIN_CSP_SCRIPT_EXTRA_SOURCES` / `SKIN_CSP_CONNECT_EXTRA_SOURCES`，
默认留空、值启动时严格校验），连带教训：**部署侧加 env，代码、compose 示例、变量表必须三处同批**。
部署文档改「最少 env」口径（变量表加必填性列）。验证门补注册强制邮箱 + 判定收敛 `internal/verifygate`
（deny-by-default + 豁免表；超管是这扇门唯一的安全出口），自救三条路（重发/换地址/退出）在拦下屏。

## 2026-11-11 · 邮件改进轮（9 提交）

起因是演示站两次真实故障与站长三个问题。五片落地，验收在本地 rig + 假 SMTP + 真浏览器。

- **验证链接改点击消费**（邮件网关预取会烧掉一次性令牌）；占位邮箱 `admin@localhost` 止血（留空
  改 NULL，拨号前拒绝并给自救文案）。
- **三封信双语 + HTML 副本**：主题只烤 accent 进色带与按钮，正文恒浅底深字（邮件客户端暗色反转
  不可控）；补 Message-ID / Auto-Submitted，From 显示名缺省站点名。
- **部署自检加发件域 SPF/DMARC**（封闭集六项→七项）；DNS 改问公共 resolver（云内网 resolver
  缓存陈旧，SPF 加好了自检还报没有）。
- **瞬断重试一次**（DATA 被接受后绝不重试）；审计时间戳改 store 钟，玩家侧发信失败落审计并进
  运行状态「近 24h 发信失败」。

## 2026-11-10 · 联盟自助诊断轮（8 提交）

站长反馈「弹窗位置不对、诊断展示可升级」，两条都落到根因而不是改数值。

- **弹窗错位**：根因是 `.user-main > *` 的入场动画留下非 none transform，抢走 fixed 后代的包含块；
  改原生 `<dialog>` + showModal() 进 top-layer，白拿焦点归位、Esc 与可访问名。
- **诊断报告按腿分家**：hub 载荷里 `status_code/headers/body` 描述的是 hub 回探那一跳，第一跳失败时
  平铺读会产出自相矛盾的表——现按键分家、未测写「未测」不编结论；本站那跳由本站自观测 TLS 版本/
  证书到期/时钟偏差（判据复用入站验签常量）；失败原因给稳定 token 三态（通过/注意/失败）。
- **顺带修**：Diagnose 外层 10s 被内层默认 5s 嵌套吞掉的超时缺陷；`check-modal-chrome` 闸
  （第一版检查打在散文上，剥注释必须做在入口）；真机抓到 `close` 事件不派发改状态自置。

## 2026-11-09 · 收口优化轮（S4–S23 + 联盟链，44 提交）

D9 任务取消/恢复走通整圈、英文管理面板 40 条说明改键、明细 upstream_code 假 hub 读数三项修复完成；
插件长步内可检查取消（`skin.jobs.cancelRequested` 加法 API，不动 hook 合约字段）；机器名双语（审计
动作 53+ 与市场名按 locale）；可访问性（107 个 th 补 scope、表补 caption、两处对比度令牌回填并
手算复核）；死代码六处清零；CI 两条失败原因修正（真库腿须 `-p 1`、gofmt 格式检查）；性能只量不改
（落地页 likes 榜与 `/me` 成本随库线性增长，测量结论供容量规划参考）。

**同日第二轮（视觉去生成感，默认主题 + 晴空琉璃）**：令牌契约两条窄闸（§3 默认值七处全是旧色板
抄本，当场纠偏）；层次不再用品牌色画（glow 改中性、`--shadow` 改 inset 顶边高光）+ 补 `--mono`；
越格值归 4 阶、场景雾永动循环删除；404 页第二真源并入令牌注入；诊断导出去 Bootstrap 色板；
晴空琉璃 3.3.0（7 个渐变字块整块删——只换值会留下隐形文字、玻璃收三站、字重字号归阶）。

**同日第三轮（主题规范三处）**：`.admin-nav-item` 幽灵类移除（全仓零命中）、SSR 皮肤库列表特异性
陷阱写进 §4、自托管像素字体栅格纪律写进 §12。

**同日第四轮（联盟 hub 站名消失）**：不带斜杠的规范地址被 ServeMux 回 307 且无 CORS 头，浏览器
整条按 CORS 拦掉；yggdrasil root/包内两层 + union 包内补规范地址注册，断言钉「恰好一个 ACAO」；
真机 A/B 收官（rig 两腿 200，生产两腿 Failed to fetch）。

**同日第五轮（名字该是人看的字）**：联盟列表列名改实话（浏览器端取名被自家 CSP 结构性拦死，删掉
不可能成功的代码）；衣柜别名优先有名字（分组取名与排序键错配，重复条目真实形状是一有名一 NULL）；
选皮肤弹窗去哈希 + 就地改名；GBK 别名静默坏数据改拒收（Go JSON 解码对非法 UTF-8 是替换不是报错）。

**同日第六轮（站名仍不显示）**：第二个 ACAO 来自宝塔 WAF「跨域设置」在响应阶段统一注入（nginx -T
搜不到、删站点配置没用），关掉即闭环；顺带量出 location 自写 add_header 会吞掉 server 层继承——
定位方法与验收进 deploy.md。

**同日第七轮（弹窗白底白字）**：`.picker-pick` 只改背景没改 color，名字一直在 DOM 里就是不在屏幕
上；同族规则扫描清零。HSTS 收进服务端 securityHeaders（https 判据，纯 http 不发一年期）。

**同日第八轮（联盟链整条对齐）**：改名/自删从不通告 hub（`SyncProfile*` 写好两周零调用者）——
三条腿统一挂 `account.Service` + 组装层守卫；SL 徽章补齐（读不到绝不显示 SL0，那是真实结论）；
`enabledFeatures` 补两项且按请求读；成员站名改服务端受控出站读取（可关）。CI 拦下重构的教训：
审计动作名必须出现在 emitter 调用里，双语闸才看得见。

## 2026-11-08 · 半套守卫与门禁盲区清账（10 提交）

- **两处「谎报完成」**：OIDC 吊销一半就报成功（错误被 `_ =` 吃掉照回 ok）；join session 表无索引
  也没人删行，hasJoined 每次全表扫（0030 补索引 + 挂进清扫器）。
- **入站校验缺口**：命名规则只管上传不管改名（改名可绕过规则）；衣柜别名不封顶不去隐形字符。
- **半套守卫三处**：SMTP 卡住时找回密码/邮箱验证两个请求挂 40 秒（注册路径早已 detached）；
  三处时间戳交列 DEFAULT、读取端按应用钟算窗口（统一到注入钟）；SPA 只写不读 `skin_lang` cookie
  把 SSR 页选的英文抹回中文（读序改 cookie 优先）。
- **门禁盲区**：check-locales 三处（seo 不在扫描面、未知前缀静默跳过、拼接键不查）+ UI 键地板
  （清 22 个死键后补）；errorgate 吃进 internal/oidc 当场抓出设备码同意页四条裸文案；
  UUID 铁律唯一回归接进真库腿。

## 2026-11-07 · 诊断模式与安全收口（18 提交）

- **真机走通诊断模式抓到三件事全修**：明细正文落库前脱敏（明文口令跟的是 90 天保留期不是 24h）；
  状态码恒 0 改 Observe 响应结束后回填；面板展开明细必 500（占位符双层套括号，此前从未真库跑过）
  补三引擎真库腿。
- **日志诊断模式 5a–5e 落地**：超管 ≤24h 自动过期诊断窗口（仅超管网页会话可开关）、明细表 0029、
  两条留存时钟分开（凭据列固定 24h、行 90 天）、面板逐行展开、读取端点不含凭据值。
- **空摘要登录洞**：未计算的 legacy 算式 + 空密码列 = 任何密码都能登录——一律先拒空摘要
  （行为变化：这类行走找回密码或管理员代设）。
- **skinDomains 带端口条目补去端口孪生**（只增不改，客户端比对的 getHost() 不含端口）；复用名重建
  收敛 ErrDuplicate 不再以内部错误冒出；SSR 页可点中·EN 对照 + `skin_lang` 服务端持久化；落地页
  answer-first 事实块；协议/旧站算式/UUID 链特征测试钉现状。

## 2026-11-05 · 安全加固复盘与 SEO/GEO（35 提交）

- **插件页主题令牌注入**（首帧即站点配色）：只注根令牌——第一版把整张主题表 link 进插件文档是
  回归（裸元素规则一起压进插件页）；抽取器防漂移闸管住九个回退值。
- **加固复盘九处「守卫只落了一半」**：主题市场三路由漏认证（面板里对谁都 403）、主题上传 16 MiB
  限额没机会生效、X-Admin-Token 压过会话把人判成机器、`skin_csrf` 多页互相顶掉、`/avatar/hash`
  兄弟路由漏私有门禁、LikePrefix 写好零调用点、登录日志留明文邮箱、安全头包装顺序漏 CustomSkinAPI、
  navigate 桥过滤可被反斜杠绕过。
- **E1 补到 OIDC**：`oidc_refresh_tokens` 并入 token_digest_v1（30 天有效期比原三列更长命，抓住
  唯一一次免二次不可逆重写的窗口）；**会话/启动器令牌只存摘要**（不可回滚升级，回滚语义写进
  deploy.md §2.5）。
- **SEO/GEO 两片**：两种语言两种 URL（`?hl=` 一等公民、hreflang、按语言列 sitemap）；皮肤库列表页
  第一屏服务端渲染（对不执行 JS 的爬虫此前这页是空的）。分页负 OFFSET 严重性上调（SQLite 会把
  超末尾页当第 1 页返回）；两个零测试的包补测（jobs 92.4% / errorgate 82.8%）；sitemap 上限单真源
  + 方向改最新优先；双语门禁第 6 条管到 `.vue` 模板区。

## 2026-11-04 · 安全段 A1–A10 与体验修正（19 提交）

- **三路审计定性**：确认无「可被外部输入驱动」的 SQL 注入（全仓 `?` 占位符 + dbx 统一改写），但补
  十个真实缺陷。两个高危：私有材质渲染面（tid 可枚举、私有图打 immutable 可推上 CDN）改本人/
  管理员 + `private, no-store`；安装抢注改一次性安装令牌 + 同事务原子占位。其余八个：分页溢出、
  LIKE 转义、source_url 校验时机、安全响应头基线、受控出站过渡地址、XFF 信任面收窄（默认行为不变）、
  错误体回显、postMessage 策略。
- **安全头两次打死自家功能被真机抓住**（plugin-assets 自己的 JS 被 CSP 拒、XFO 连自家 iframe 一起
  拒）——安全头这类全站中间件，验收必须包含被它约束的那个功能。
- **体验批（B1–B6）**：皮肤库上传入口、我的材质搜筛、穿到角色闭环、选人弹窗、面板「站内材质」
  工作面（行上下架/撤销判定/删除 + 新开 strike 端点）、任务队列取消恢复、审计可查；措辞与错误码
  修正（材质指纹、删除不存在的材质不再答「角色不存在」）。

## 2026-11-03 · 管理面板补页与材质生命周期（13 提交）

- **面板补三页**：材质、操作审计、任务队列（此前只有接口无前端消费者）；双语门禁第五条（视图
  引用的键必须真的存在，当场抓到三处裸键）。
- **真机抓出两处语义错位**：上传可见性复选框极性反了；重载按钮文案像加载状态。
- **违规内容地址上传硬拦**（一处覆盖 web 表单/插件桥/私有导入/launcher-api 四条路径，新码
  `texture.violation_reupload`）；**SQLite 行 id 不再回收**（AUTOINCREMENT + 已装库幂等重建，
  回收的 id 会把处置历史挂到无辜新材质上）；`fsck` 体检命令；空库安装向导 503 不再说「昵称被占」；
  面板测试发信 12s 内给结论。

## 2026-11-02 · 多引擎、错误契约与上手门槛（67 提交）

当天体量最大的一轮：四引擎落库、错误契约不可逆变更、双语 SSR、上手门槛两轮，全部逐片实测。

- **数据库引擎扩到三种（MySQL/MariaDB、SQLite、PostgreSQL）**：`internal/dbx` 统一占位符改写与
  时钟、`internal/dialect` 收全部引擎差异、DDL 拆三套等形树（列与索引逐棵比对由测试把关）；方言
  AST 门禁守住方言层之外的 MySQL 专有写法；CI 集成矩阵从 2 条扩到 6 条。blessing 导入源/目标各自
  选引擎，PostgreSQL 目标显式 id 导入后自动对齐序列。
- **错误契约与本地化（两条口径变更，不可逆）**：每个非 2xx 带稳定 `code`（errorgate AST 闸
  钉住，webapi 167 + adminapi 184 处归零）；`message` 改英文、`error` 等于 `code`，中文文案由
  `errors.<code>` 词典承担（103 码 × 2 语言，check-locales 双向钉）。凭据类错误文本只进日志；
  account 的 code→status 映射归位到自己的类型。
- **材质闭环三件套**：手臂模型按像素判定（不再采信表单声明）；旧 22×17 披风入库前补边（只作用
  新上传）；材质生命周期——举报处置状态化（下架单事务、违规不可转公开）、彻底删除留墓碑 +
  引用清点 409/`?force=1`、上传/删除按内容地址取 advisory lock 收敛并发。
- **邮箱验证闭环 + 站内通知中心**：单次链接令牌 → 点击消费 → 置标志，宽限期让门真能开；
  **改邮箱清验证标志并作废在途链接**（SQL 赋值顺序是坑）；notifications 表（封闭 kind + 事发时
  材质名快照 + 90 天保留）+ 拉取式未读角标。
- **衣柜塌缩 + 叫法统一**：换肤可穿集合 = 自己上传 ∪ 衣柜收藏（对齐 blessing「收藏即能穿」），
  上传即自动入柜 + 0022 回填；纹理→材质、♥→收藏，一个「改名」拆成三件具体的事；**封禁补 Web
  登录拦截**（原先 -1 只挡启动器和后台）。
- **上手门槛两轮**：上传限额理顺（1 MiB 传输层截杀大皮肤改路由放行 + handler 收口）、失败原因
  分码（尺寸/像素炸弹/元数据/非 PNG 四因四码）、登录锁定倒计时（429 带 `retry_after_seconds`）、
  42 处原生对话框全部改应用内 `<dialog>`（沙箱 iframe 没有 allow-modals，confirm 必须委托宿主）、
  待决态与 in-flight 守卫、58 处横幅补 live region、玩家帮助中心 `/help`（未登录可读）。
- **服务端渲染双语（U12/U13）**：`internal/webi18n` 两份目录 + 语言判定（cookie → Accept-Language
  → zh-CN），落地页/详情页/设备授权页/404 全入表；check-locales 扩 SSR 四条检查；「换肤下拉改读
  /me/wearable」「列表改服务端分页与搜索」同批。
- **管理端「角色管理」四条路由从来没通过**（路由绑 `{pid}`、handler 读 `"id"`，静默 400）——补
  routeparams AST 闸：路由声明的每个参数必须被 PathValue 读到，反向也查。
- **工程与供应链**：前端工具链三条大版本同批落地（vite 6→8 / plugin-vue 5→6 / vue-i18n 9→11，
  npm ci 归零 vulnerabilities）；CodeQL 首轮清零（4 条改代码、11 条带 `文件:line` 理由按误报关闭，
  不为讨好扫描器改写足够强的守卫链）；Dependabot 首批 6 条按 `not_used` 关闭并记判定依据；
  运行时 base 镜像 alpine 3.20（支持期已过）→ 3.24 + CI `pull: true`；dependabot.yml 上线四类
  更新周检；README 大幅精简（中 217→115 行）。
- **发版门禁与五项修正（v0.5.0 前置）**：覆盖率地板 40.0 进 server job（含 0% 包白名单）；
  面板密钥只写不读（空值=保持、清除显式 clear）；纹理 URL 基址单一真源（`internal/siteurl`，
  site_url 覆盖发生在监听之前）；未知 SKIN_* 变量启动即警告（KnownEnv 三向闸）；全量文档清查 +
  deploy.md 环境变量重建为 50 键分组全表。

## 2026-11-01 · v0.5.0 发布（47 提交）

- **v0.5.0 发布**：tag `v0.5.0`，镜像 `ghcr.io/yimingzhanshen/skin-nexus:sha-<发版提交>`；本轮范围 =
  公共纹理哈希去重、受控出站、持久任务队列与 skin-importer、主题市场、材质生命周期闭环、错误契约
  与质量闸。**口径变更两条不可逆**：非 2xx 带 `code` 且 `error == code`；`message` 改英文、界面
  文案由词典承担。
- **真机验收（生产）当场抓四项已修**：管理员无筛选材质库 500（空 WHERE）；`error`/`code` 两面
  不一致；33 处 500 吞原因（新增 writeLogged/writeInternal）；message 中文漏网两条。
- **市场零配置 + 主题市场上线**：官方注册表地址与验签公钥编译内置（零 env 开箱可用）；主题市场
  （独立 Ed25519 密钥、四道校验、热生效）+ 本地上传 + `pack-theme`/`registry --kind theme`。
- **默认主题 v3.3 六阶段**：令牌层补齐（--panel-2/--accent-ink 死引用激活、间距/层级刻度）、
  组件层统一（Pager/EmptyState/ToastHub/.tabs）、响应式（汉堡抽屉、44px 触摸）、可访问性
  （label/skip-link/alt）、打磨、单一真源（theme-base.css，SPA @import + SSR embed）。
- **私有预览授权修复**（/preview 对所有者/管理员放行、其余 no-store）；官方插件 UI 统一主题令牌；
  自定义页脚与贴底布局；运行状态扩展（构建信息/部署环境/版本注入）；竞品取证第三轮（快照口径
  重写、Drasl 补录、正版绑定出方案不出实现）；复选框拉伸修复。

## 2026-10-31 · 任务队列、材质元数据与渲染修正（43 提交）

- **插件 iframe 主题令牌**（`init.theme`）与插件资产缓存失效（URL 带 `?v=` + must-revalidate）；
  插件 i18n（`nav.<page-id>` 随宿主语言）。
- **持久任务体系补全**：每步结束释放租约并重排（取消/续跑不再等 30s）、`delayMS` 步距、取消中任务
  不被 Fail 复活、worker 按插件串行持 90s 租约、MySQL 5.7 兼容（保留字列、datetime 精度）、
  `run_after` 改 Go 时钟（+08 会话推迟 8 小时的根因）；`skin-importer` 改每条皮肤一个 step 防限速。
- **材质元数据与举报**：`detail_md/source/source_url` + texture_reports（0017），二创/转载必须给
  http(s) 来源；详情页渲染消毒描述 + 举报 dialog；管理端举报处理页；非 UTF-8 元数据拒收。
- **渲染修正**：legacy「背景透明」规则复刻（白 overlay 不再渲成白头）、躯干背面 UV 修正（u36→u32），
  预览统一带 `?v=5`；详情页 3D 查看器改用 `/texture-render/{hash}`。
- **公共纹理哈希去重**（`public_dedupe` + 唯一索引，0015 回填）；受控出站 `net:http`；持久任务
  `schedule:jobs`（0016）；`skin-importer` 上线（第 12 个官方插件）；模块化 UI 入口（邀请码/Union
  关闭即隐藏）；CDN 真实 IP 解析面板化；初始化账号升超管（幂等）；KV 配额 opt-in；
  前端启动并行请求 + 路由拆 chunk（入口 439→207 KB）。

## 2026-10-30 · SEO/GEO 基建（5 提交）

SEO 标题长度引导（不足 15 字符自动补全 + 字符数提示）；WebSite + Organization JSON-LD、
`og:site_name`、Twitter Card、`/llms.txt` 公开页面地图；README 界面预览四张截图；
零编辑部署 `docker-compose.quickstart.yml` + README 首屏可复制命令。

## 2026-10-29 · 打磨与社区基建（3 提交）

插件管理页重排（自适应卡片行、权限折叠）；CI 修复与提速（签名脚本、依赖缓存、concurrency）；
社区准则补齐（CoC/SECURITY/无障碍声明/issue 与 PR 模板）、`<html lang>` 随语言更新。

## 2026-10-28 · v0.4.0 与通用扩展面（10 提交）

- **v0.4.0 / 通用扩展面**：slot 全接线（新增 3、删 3 未接线 ID）、`ui.forms` 宿主表单字段、
  `media:avatar` 头像 302、`profile.update.check`/`player.rename.check` guard、`skin.host.info()`
  内省、本地上传信任分级（verified/unknown-key/unsigned/invalid）+ 摘要绑定风险确认；新增 4 个
  官方插件；0014 plugin_meta.trust/signer。
- **Launcher API v1**：bearer 路由档（Ygg/OIDC token→uid，无 cookie/CSRF）、`internal/account`
  共享账号服务、插件账号桥、base64 二进制上传；官方 `launcher-api` 插件 16 端点 + OpenAPI。
- **插件市场仓库化**（源码迁 skin-nexus-plugins，PR 投稿 + CI 签名）；**v0.3.0 签名市场首发**
  （skin-plugin CLI、registry、Pages 分发）；插件平台 v2（P0+P1：manifest v2、四档路由、
  命名空间数据、sandbox iframe、健康/路由/日志）+ P2 Core（Ed25519 registry、原子替换、
  升级回滚）；API 收敛（只认 hookApi: 2）；加载硬化。

## 2026-10-27 · 插件宿主落地与 v0.2.0（13 提交）

- **插件宿主 v1（goja）**：manifest 校验、单插件 VM 超时/panic fail-open、6 hook 挂载、
  只读动态路由、启停/重载 + 审计、管理面板「插件」页；examples 两个离线示例 + plugin-spec。
- **v0.2.0 发布**：A1 自助找回、A2 Mojang 兜底、C1 登录/通信日志、SSR SEO 内容页、v3 视觉体系、
  HTTP 超时与优雅停机（SIGTERM 8s 排水）。
- 前端逻辑修复批 A–C、admin 视图 lint 存量清零（31 条）、晴空琉璃 3.0→3.2 迭代、主题上传脚本
  加固（PS5.1 编码事故驱动）、开源仓库整理（删 PoC/蓝图/重复规范）、隐私修复（学号样例假值化）、
  全量文档审计 25+ 处。

## 2026-10-26 · v3 视觉体系与 A1/A2/C1（28 提交）

晴空琉璃「差异最大化」样板 v3 + 主题能力边界规范终版；v3 全站视觉「月下仙山」（token 架构、
分栏场景认证、图标导航）；上传拖放 + 选肤 3D 预览、Union 黑名单翻页、公告 markdown 渲染；
**A1 找回密码**（SMTP 全链路：防枚举/单次令牌/面板热配置）、**A2 Mojang 兜底**（出站防护 +
热开关）、**C1 运维观测面**（登录与通信日志，90 天保留）；竞品对照矩阵上线。

## 2026-10-25 · 正式切流与 v0.1.0（24 提交）

- **正式切流完成**：67 用户 / 61 纹理零丢行、UUID 零漂移、签名钥连续性实测。
- **性能实测**（2 核 / 3.5GB 生产 VPS）：落地页 ~600 RPS、纹理分发 5182 RPS、Yggdrasil 元数据
  2365 RPS，全程零错误。
- 站点 Logo 全家桶、服务端渲染访客首页 + 逐页 SEO meta、高清皮肤原生分辨率渲染 v3 + UV 亚纹素
  采样（撤销降采样方案）、预览 URL 版本化（破一年 immutable 缓存）；启动器深链/拖拽载荷修复、
  UI 自定义体系修复 + CONTRIBUTING、三路文档静态审计、英文 README、**v0.1.0 首发**。

## 2026-10-24 · 管理面板对齐与用户中心（31 提交）

- **管理面板对齐 blessing B1–B5 全批**：侧边栏/仪表盘/运行状态（B1）、用户管理表 + 权限三护栏
  （B2）、角色管理表（B3）、站点配置扩白名单（B4）、Union 运维按钮 + 联合黑名单代理（B5）；
  令牌双档 TTL；settings 审计不落密钥明文。
- **用户中心 A 级批次**：自助端点 + 侧边栏多页（仪表盘/衣柜/角色/资料）；公告 Markdown 双层消毒 +
  site_url 接线。
- **皮肤库全栈**：列表筛选/搜索/排序/分页、点赞=入柜、可见性三档；服务端头像/预览渲染接口
  （对齐 blessing TextureController）；头像面部裁剪对齐老站语义。
- **Union 配置 options 化 + 热切换**（关态门禁先于鉴权、hub 公钥现取）；MySQL 5.7 兼容两处
  （COLLATE 列侧、prepared 1267）；公开迁移手册 `docs/migration.md` 上线。

## 2026-10-23 · P1 主干与迁移导入器（60 提交）

立项后最密集的一天：兼容面收口、P1 功能主干、迁移导入器与四路审查修复同时推进。

- **P1 功能主干四件**：改密端点 + 面板；衣柜 closet（1:1 legacy user_closet）；邀请码模块（1:1
  线上魔改版：存储/注册流/管理面，CSV 发码归插件候选）；ygg_rate_limit（滑动窗口 + 失败锁定
  双层）——限流 429 偏差备案同步。
- **迁移导入器 apply 路径**：ID 1:1 保留、幂等、五步清洗接线；启动追踪迁移（方案 A，既有库自动补
  新迁移）；加密数据兼容加固（PHC 短路 + 密码算法分类）；duplicate-collision 匹配带 SQLSTATE
  真实格式（崩溃循环根因）；生产 dry-run 对账实录入盘。
- **Yggdrasil/OIDC 面**：`require_verification` 门改配置开关（默认关，拆除无验证邮件流时的进服
  死胡同）；skinDomains 对齐旧站公式（Union 成员域聚合白名单）；双态 token resolver 补不透明
  token 回落；OIDC 路由被 webapi 子树抢路由修复（device 页/授权管理页 404 根因）。
- **四路审查修复**：迁移链加固 + 凭据/令牌生命周期（切流验收前置）、限流器防护 + userapi 真状态码、
  UI 审查两批（衣柜 i18n 键、错误信封全解析、remap 目标域）、union_kv 持久化（hub 密钥跨重启
  续存）、管理端删号通告 hub（SyncProfileDelete 落地）；切流前置条件完成收官。
- 兼容矩阵文档上线（实测基线 2026-10-23）；MUA remap 收敛；测试夹具唯一化（撞昵称/撞身份修复）。

## 2026-10-22 · 立项与一期 M0–M5（15 提交）

- **立项**：三仓库（blessing-skin-server / yggdrasil-connect / authlib-injector）源码级分析、
  技术栈冻结 **Go + Vue 3**、插件 v1 = goja；建仓 `YimingZhanshen/skin-nexus`（AGPL-3.0，署名 YMZS）。
- **一期 M0–M5**：Yggdrasil 全端点契约测试、密码 12 算式移植、纹理管线、migrate 引擎与 CLI、
  Vue 前端与管理面板、公开 API、CI 与文档。
