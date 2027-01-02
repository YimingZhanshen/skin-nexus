---
description: "SkinNexus 插件创作规范（宿主 v2）：plugin.json 清单、权限声明、路由/UI/store/jobs 契约与给 AI 的提示词模板。"
---

# SkinNexus 插件创作规范（plugin-spec）—— 宿主 v2

> 面向想为 SkinNexus 写插件的人（包括让 AI 代劳）。**零构建原则**：插件 = `plugin.json` +
> 一个入口 JS（可选静态 UI 目录），不需要 Node/打包/编译；放入 `<data>/plugins/<name>/`
> 后在管理面板「插件」页重载即被发现并生效（无需重启进程）。
>
> 宿主实现：`server/internal/plugin/`（校验规则以代码为准，本规范与代码逐项对齐）。
> 当前只有**单一插件 API 版本**（`hookApi: 2`）。项目尚无存量第三方生态，不维护旧版兼容层。

**本规范怎么读**：第一次写插件 → [§2](#_2-安装-启用-停用-重载)（目录）→ [§3](#_3-plugin-json-字段)（清单）→
[§4](#_4-权限声明)（权限）三节起步，要 UI 再进 [§8](#_8-ui-ui)；抄现成的 → [§11](#_11-示例与官方插件)
的三个夹具与 12 个官方插件；直接让 AI 写 → [§13](#_13-给-ai-的提示词模板) 整段粘走。
运行时深水（iframe bridge 方向规则、主题令牌注入时机）都折进折叠块，**出问题再读**。

| 章节 | 内容 |
|---|---|
| [§1](#_1-信任模型与安全边界) 信任模型 | goja 非沙箱、超管网页会话、签名等级 |
| [§2](#_2-安装-启用-停用-重载) 安装与生命周期 | 目录约定、重载语义、签名 bundle |
| [§3](#_3-plugin-json-字段) plugin.json 字段 | 必填/选填、各项上限 |
| [§4](#_4-权限声明) 权限声明 | 权限 ↔ hook/服务 对照表 |
| [§5](#_5-配置-skin-config) 配置 | JSON Schema 子集、secret 字段 |
| [§6](#_6-命名空间数据-skin-store) 命名空间数据 | kv/collection、限额、迁移 |
| [§7](#_7-路由-skin-route-manifest-routes) 路由 | 五档位、CSRF、body 上限 |
| [§8](#_8-ui-ui) UI | iframe 页面/插槽、bridge、宿主表单 |
| [§9](#_9-事件与-guard) 事件与 guard | 目录、payload、onError 策略 |
| [§10](#_10-基础-hook) 基础 hook | 过滤器、头像、内省、桥、出站、任务、第三方登录 |
| [§11](#_11-示例与官方插件) 示例与官方插件 | 夹具、12 个官方插件、投稿 |
| [§12](#_12-非目标与边界) 非目标与边界 | 不做什么、兼容策略 |
| [§13](#_13-给-ai-的提示词模板) AI 提示词模板 | 整段粘给 LLM |

## 1. 信任模型与安全边界

- **只装你信任的插件**。插件代码在**服务进程内**的 goja VM 中执行：没有网络、没有文件系统、没有定时器、
  没有 `require`，但**不是沙箱**——它能通过声明的 hook/服务影响响应内容，且与宿主共享进程内存。
- v2 的配置、数据、UI、路由全部走**宿主托管服务**：插件不直接接触 MySQL、宿主表、任意文件或任意网络。
- 启用/停用/重载/配置修改**仅超级管理员（permission=2）网页会话**可操作；`X-Admin-Token` 机器通道一律拒绝。
- 插件默认 **disabled**：放入目录不会自动执行，必须显式启用。
- 所有启停/重载/配置修改写审计（`plugin_enable` / `plugin_disable` / `plugin_reload` /
  `plugin_config_update` / `plugin_guards_bypass`）。
- UI 第三方代码只能运行在 sandbox iframe 中（不带 `allow-same-origin`）；不要尝试把插件 HTML 直接注入主 SPA。
- 安装来源与签名等级会写进 `plugin_meta` 并在后台「插件」页标注：
  `verified`（可信签名）、`unknown-key`（未知密钥）、`unsigned`（未签名）、`invalid`（签名/摘要不匹配）。
  市场安装**只接受 verified**；本地上传的其余三档必须由超管在风险弹窗中显式勾选确认后才可安装，
  且确认绑定包摘要（`expectDigest`），换包即失效。

## 2. 安装 / 启用 / 停用 / 重载

```
<data>/plugins/<name>/
  plugin.json       # 必需：清单
  index.js          # 必需：入口（文件名由 entrypoint 指定）
  ui/               # 可选：声明为 ui.assets 的静态资源
```

- 放入目录后需在面板**重载**才会被发现（也可重启进程，二者等价）。
- 管理面板「插件」页可启用/停用/重载、编辑配置、查看健康/路由/最近日志。
- 修改入口 JS 或 UI 资源后必须**重载**（或重启）才生效。
- 推荐安装方式：上传/市场安装**签名 bundle zip**（含 `plugin.json`、`index.js`、`market.json`、`bundle.json`）。
  宿主校验 Ed25519 签名 + 内容摘要后，在暂存目录解压并按切换日志发布，新装默认 disabled；
  升级保留启停状态并保留上一版用于回滚。市场安装的未签名/未知密钥/签名错误包一律拒绝；
  本地上传可在风险确认后安装，并在插件列表永久标注来源与信任等级。
- 作者打包/签名/发布 registry 的完整流程见 [`plugin-publishing.md`](plugin-publishing.md)。
- 安装状态位于 `<data>/plugins/.state/`。手动放置的开发目录不带签名保证。宿主将可核验的目录摘要写入 SQL 清单快照，托管替换时据此识别手动安装的旧版。目录已变动、缺少摘要或超出摘要读取上限时，不能自动恢复该副本。
- 托管激活失败后，恢复旧实例前核对版本、来源、摘要、清单和启用状态。清单比对允许数据库重排 JSON 对象键，目录摘要仍按原始文件字节计算。各 VM 使用计算摘要时读取的同一份入口脚本。重新注册的拒绝范围也必须与 SQL 快照一致。核对失败时实例显示错误，继续保护已提交的守卫范围。
- 安装与回滚在切换目录前记录包来源、签名状态和文件摘要。升级逐层保留新模式仍声明的配置。新版本提交后才替换上一份回滚目录和公开配置，升级失败或提交前中断时原回滚点仍可用。回滚沿用加密存储中的当前密钥。
- 宿主检查候选文件的写入、同步和关闭结果，从叶目录向上同步到暂存父目录，写入切换日志和公开配置回执后才改名。现役目录切换后同步两端的父目录，再提交数据库。提交后发布来源记录，将原回滚点移入待清理区，晋升并校验新回滚目录和回执，最后清理旧副本和日志。恢复可重放未完成的晋升。
- 目录同步依赖操作系统与文件系统支持。在不支持刷新目录句柄的 Windows 文件系统上仍检查文件同步和改名结果，但断电后目录项可能丢失。数据库与文件系统无法联合原子提交，请同时备份两者，缺失目录的修复步骤见 [部署手册](deploy.md)。
- 静态资源按已发布的插件版本、文件和主题共享并发读取结果。单个文件上限 8 MiB，全进程在用的资源缓冲预算为 64 MiB，最多同时传送 256 个正文，超限返回 503。HEAD 和命中缓存验证的 304 响应无需读取文件正文。
- 启动时逐个恢复未完成的切换，再核对目录内容。恢复失败的插件单独标为错误。已管理的目录被改动后需重新安装，版本号相同也不能沿用原签名。
- 事件、Guard、钩子、路由和任务处理函数只在入口脚本加载时注册。宿主在账号服务和已启用的 Union 回调全部接好后才领取任务。取消中的任务若因停机失去执行者，租约过期后会转为已取消。

### 2.1 签名 bundle 格式

```text
player-notes_1.2.0.zip
  plugin.json          # hookApi=2 清单
  index.js
  ui/...               # 可选
  bundle.json          # {"name","version","keyId","signature"}
```

`bundle.json` 的 Ed25519 签名覆盖除它自身外的全部 zip 条目内容摘要（按路径排序）。
每个摘要输入条目为 `path + NUL + entry SHA-256（小写十六进制）+ newline`，目录不进入摘要；
签名 payload 保持为 `name + "\n" + version + "\n" + contentDigest`。
`dist.sha256`（市场）覆盖 zip 字节，`bundle.json` 签名覆盖解压后的内容。两层都必须通过。

宿主在摘要前拒绝超过 4096 个条目，并在打开条目前检查声明大小与压缩比：
单条目不得超过 32 MiB，压缩比不得超过 200。摘要读取还按实际解压字节执行同样的单条目上限，
且全部摘要条目的实际解压总量不得超过 64 MiB；不能只信任 zip 头中的声明大小。
`bundle.json` 通过有界读取加载，不得超过 1 MiB。管理员在「插件市场」上传/安装；
name/version 不一致、zip 越界一律拒绝。
本地上传未签名/未知密钥/签名错误的包时，后台先展示检查结果（插件名/版本/权限/签名等级/密钥/摘要），
超管勾选风险确认后才能安装；市场路径没有这个覆盖开关。

## 3. plugin.json 字段

| 字段 | 必填 | 说明 |
|---|---|---|
| `name` | ✅ | 唯一 ID，必须等于目录名；`^[a-z0-9][a-z0-9_-]{1,63}$` |
| `version` | ✅ | 字符串，≤64 字符，须是 `x.y[.z]`（可带 `v` 前缀；预发布后缀如 `1.0.0-beta` 会被版本比较拒绝） |
| `hookApi` | ✅ | 必须为 `2`（单一 API 版本） |
| `entrypoint` | ✅ | 目录内单个 `.js` 文件名（拒绝 `..`/绝对路径/符号链接） |
| `permissions` | ✅ | 声明的能力数组（见 §4）；未知权限直接拒绝加载 |
| `runtime` | ⬜ | v2 目前只接受 `goja`（native/sidecar 为后续路线） |
| `minServer` | ⬜ | 最低宿主版本，`>=x.y[.z]` / `<x.y` 组合；不满足则标记错误 |
| `title` / `author` / `homepage` / `description` | ⬜ | 展示元数据 |
| `config` | ⬜ | v2 配置 schema（见 §5） |
| `store` | ⬜ | v2 命名空间数据声明（见 §6） |
| `routes` | ⬜ | v2 路由声明（见 §7） |
| `ui` | ⬜ | v2 页面/插槽/表单/资源/i18n（见 §8） |
| `net` | ⬜ | 受控出站 HTTP（GET 与有界 POST，见 §10.4） |
| `login` | ⬜ | 第三方登录 provider 声明（`providers:[{id,label}]`，必须同时声明 `login:provider`，见 §10.6） |
| `jobs` | ✅ | 持久任务处理器声明（`schedule:jobs`，见 §10.5）；名称唯一、≤8 条，超时与重试上限由宿主校验 |
| `media` | ✅ | 外部媒体重定向白名单，如 `{"avatarHosts":["cdn.example.com"]}`（`media:avatar`，见 §10.1） |
| `requires` / `conflicts` | ✅ | 安装/启用计划强制执行：宿主版本不满足、缺依赖或撞冲突 → `canInstall=false` 并列出原因 |

上限：脚本 ≤1 MiB、manifest ≤64 KiB、单插件路由 ≤32、全局路由 ≤64、插件总数 ≤64、UI 页面/插槽各 ≤32。

## 4. 权限声明

权限是**声明式 + 加载时校验**：注册某个 hook/服务却未声明对应权限，插件加载失败并显示原因。

| 权限 | 允许 |
|---|---|
| `profiles:read` | `onUserProfileFilter` |
| `textures:read` | `onTextureURLFilter` |
| `textures:write` | `onTextureUploaded` |
| `auth:hooks` | `onUserLifecycle`、`onAuthPhase` |
| `http:routes` | public 路由 |
| `http:routes:session` | v2 session 路由 |
| `http:routes:admin` | v2 admin 路由 |
| `http:routes:superadmin` | v2 superadmin 路由 |
| `http:routes:bearer` | v2 `bearer` 路由（`Authorization: Bearer`，无 cookie/CSRF） |
| `config` | `skin.config` |
| `store:kv` | `skin.store.kv` |
| `store:docs` | `skin.store.collection`、`onInstall`/`onUpgrade` |
| `ui:page` / `ui:slot` / `ui:assets` | UI 页面 / 插槽 / 静态资源。实际形态由 manifest 的 `ui` 段决定并做结构校验（槽位白名单、iframe 必须配 `ui.assets`），这三个名字是 UI 面的声明位 |
| `ui:forms` | `ui.forms`：注册/上传的宿主渲染字段 |
| `media:avatar` | `onAvatarFilter` + `media.avatarHosts` |
| `account:read` | `skin.account.get/limits` |
| `players:read` / `players:write` | `skin.players.list/get` / `create/rename/delete/setTexture` |
| `events:subscribe` | `skin.events.on` |
| `auth:guards` | `skin.guards.on` |
| `net:http` | `skin.net.get` / `skin.net.post`；manifest 必须声明 `net.http` |
| `login:provider` | `skin.login.provider`；manifest 必须声明 `login`（见 §10.6） |
| `mail:send` / `cli:commands` / `plugins:invoke` / `audit:write` | 合法权限名，但宿主当前不提供对应运行时面；声明它们不会多出任何能力 |
| `schedule:jobs` | `skin.jobs.register/submit/list/status/cancel/resume`；manifest 必须声明 `jobs` |
| `plugins:read` | `skin.host.info()` / `skin.host.hasPlugin()` 只读内省 |

## 5. 配置（`skin.config`）

`config.schema` 是 JSON Schema 子集：

```json
{
  "type": "object",
  "required": ["token"],
  "properties": {
    "message": { "type": "string", "default": "hello" },
    "count": { "type": "integer", "minimum": 1, "maximum": 10, "default": 1 },
    "mode": { "type": "string", "enum": ["a", "b"], "default": "a" },
    "token": { "type": "string", "format": "secret" }
  }
}
```

- 支持 `type`（object/string/integer/number/boolean/array）、`properties`、`required`、`default`、
  `enum`、`minimum`/`maximum`、`format: "secret"`、`x-ui`（text/textarea/select/checkbox/password/number/list）。
- 未知字段/类型不符/越界/缺必填会在保存时返回 400；加载时配置非法会把插件标记为 error。
- 根对象及任意深度对象的字符串属性可用 `format: "secret"` 或 `x-ui: "password"` 标记为密钥。数组只支持公开的 string、integer、number 元素，清单校验拒绝在 `items` 声明上述敏感注解。旧包若曾将密钥放在数组中，请轮换密钥并改用对象属性，同时检查旧配置、回执和备份。
- 同一对象内禁止声明仅大小写不同的两个密钥名。宿主按完整属性路径生成定长存储键，点号按字面处理，顶层密钥禁用 `~nested:` 前缀。兼容读取按原名存储的旧顶层密钥，精确区分大小写。密钥不能声明默认值，含密钥的对象请在各个公开字段上设置默认值。
- 后台只返回掩码。保存时省略密钥或原样提交 `********` 会保留已有值。空字符串清除可选密钥，必填密钥缺失或清空时保存失败。公开配置与密钥更改一起提交。
- 配置行不存在时保存失败，整笔事务回滚。提交回执异常时，宿主在新事务内锁定配置行，重读公开字段与密钥。若重读失败，后台表单和脚本读取会报错。保存、重载、启用、安装和回滚都必须先完成这次核对。新宿主也会先核对未决激活，并在锁定元数据后读取配置与密钥，避免导入已被轮换或删除的旧值。
- 新清单始终严格校验。升级时单独检查历史声明，允许修正已清理的数组密钥、组默认值、大小写冲突和保留前缀。已删除的嵌套密钥留下的无用空对象会被清理，有其他设置的对象会保留。仅凭同名同版本的磁盘包不能把旧值认定为公开字段。缺少可信声明或存在歧义值时的恢复步骤见 [部署指南](deploy.md)。
- 旧版公开配置中待迁移的顶层和嵌套密钥在成功激活或保存时一并加密并移除明文。若此时直接进行托管替换，宿主先单独提交待迁移的密钥与清理后的公开配置，再生成新回执。已有密文优先，回滚回执只保存公开配置，不能用来导入密钥。
- 若密钥读取或解密未完成，宿主拒绝配置写入和会覆盖旧配置的替换，包括只改公开字段、传回掩码或清空密钥。原配置和密文保持不变。恢复原密钥及数据库访问后重新加载。普通字段校验失败且密钥已完整读取时仍可用掩码修复配置。
- 手动升级后若启动时缺少新必填值，修复表单只预填已声明且有效的公开字段和密钥掩码。通过校验后，配置声明、公开值与密钥更改一起提交。保存不会启动候选脚本或改变已提交的守卫范围。重载或重启时重新校验磁盘包和配置，成功加载后才发布新实例。
- 运行中的插件通过 `skin.config.get(key)`、`skin.config.all()` 读取配置，正常保存后立即生效。

## 6. 命名空间数据（`skin.store`）

插件**不能**直接访问数据库或宿主表；只能使用自己声明的命名空间。

```json
"store": {
  "schemaVersion": 1,
  "kv": { "maxKeys": 50000 },
  "collections": { "notes": { "maxRows": 1000, "maxBytes": 65536 } }
}
```

```js
skin.store.kv.set("last", "value", { ttlMS: 86400000 });
skin.store.kv.get("last", "default");
skin.store.collection("notes").put("id1", { text: "hello" });
skin.store.collection("notes").list({ prefix: "", limit: 100 });
```

- KV：单值 ≤64 KiB；默认每插件 ≤1000 keys，可用 `store.kv.maxKeys` opt-in（硬顶 50000，
  适合需要按条目记录游标的导入类插件）；支持 TTL。
- 集合：单文档 ≤256 KiB（且受 `maxBytes` 约束），每集合 ≤1 万行（且受 `maxRows` 约束）。
- 宿主托管迁移：`schemaVersion` 递增时，在启用/重载时调用
  `skin.store.onInstall(fn)`（0→N）或 `skin.store.onUpgrade(fn)`（旧→新，`fn` 收到 `{from,to}`）；
  即使插件已停用，宿主也会在执行入口或替换回滚副本前检查数据版本。省略数据模式或声明为 0 均按 0 比较。存量版本更高时拒绝降级，保留当前安装和回滚副本。
  重载先停止旧 VM 接受新调用，等待在途回调结束，再启动候选版本。各 VM 入口的存储写入、迁移数据、版本标记、队列调整和插件元数据在同一事务中提交。提交回执丢失时按事务标识核对数据库，确认回退后才恢复旧 VM。无法确认时停止该插件，恢复数据库连接后重启宿主重新加载。
  迁移只能调用 `skin.config` / `skin.store`。
- 禁用不删数据。普通卸载保留配置、密钥、命名空间数据、回滚点和任务，兼容版本重装后可继续执行。
- `DELETE /api/admin/v1/plugins/{name}?purge=1` 停止该插件的运行时，删除其全部任务（包括已认领任务）、配置、密钥、KV、文档、迁移和安装记录，同时清除回滚目录、回执和切换暂存文件。成功后无法通过回滚或同名重装恢复旧配置与任务。审计 `plugin_uninstall` 记录 `purge` 值。
- 启动时清理 `.state/staging` 中可识别的遗留 ZIP 和解压目录。目录异常或单项清理失败时记录警告，继续扫描其余条目和加载插件。安装仍需可用的暂存区。彻底卸载清理该插件的遗留暂存目录和已失去持有者的匿名上传，清理失败会报错。旧版无归属的随机目录只在启动时清理。持有文件锁的暂存区和无法识别的条目予以保留。

## 7. 路由（`skin.route` + manifest `routes`）

所有插件 API 在 `/api/plugins/<name>/...` 下。**manifest 是权限与策略的唯一来源**，运行时注册必须与声明一致：

```json
"routes": [
  { "method": "GET",  "path": "/notes",      "tier": "session" },
  { "method": "POST", "path": "/notes",      "tier": "session", "bodyLimit": 16384, "csrf": true },
  { "method": "GET",  "path": "/notes/{id}", "tier": "session" },
  { "method": "GET",  "path": "/files/{rest...}", "tier": "public" }
]
```

```js
skin.route("GET", "/notes", function (req) {
  return { items: [], user: req.user.id };
});
```

| 档位 | 鉴权 | CSRF | 注入 |
|---|---|---|---|
| `public` | 无 | 不适用 | 无 |
| `session` | `skin_session` | 非 GET 必须 | `req.user = {id,nickname,permission,admin}` |
| `admin` | permission > 0 | 非 GET 必须 | 同上 |
| `superadmin` | permission = 2 | 非 GET 必须 | 同上 |
| `bearer` | `Authorization: Bearer` | **不需要** | `req.user`（Ygg/OIDC token → uid） |

- bearer 档由宿主 `BearerResolver` 解析：接受不透明 Yggdrasil access token 和 OIDC
  access token（Yggdrasil Connect scope），`permission < 0` 返回 403；401 带
  `WWW-Authenticate: Bearer`。原生客户端无需 cookie/CSRF。

- 请求对象：`{method, path, params, query, body?, user?, ip, headers}`；**不含 cookies**。
- 只读安全 header 子集（content-type/accept-language/user-agent/origin/x-request-id）。
- 路径参数：`{id}` 单段、`{rest...}` 末尾捕获；禁止 `..` 与 `/_csrf`（宿主保留）。
- body 默认 64 KiB，最大 1 MiB；声明 `bodyEncoding:"base64"` 的路由可到 4 MiB，
  原始字节以 base64 字符串传入（JSON 请求仍按 JSON 解析）。响应 1 MiB；
  每路由可声明 `rateLimit`（如 `"60/m"`）与 `timeoutMS`（100–10000，默认宿主 1s；
  二进制上传建议 10000）。
- 请求体必须是单个完整 JSON 值（`Content-Type: application/json` 时），尾随多余内容会被拒绝：非法或畸形 JSON 返回 `400 plugin.body_invalid`；只有真正超出 `bodyLimit` 才返回 `413 plugin.body_too_large`。
- CSRF：`GET /api/plugins/<name>/_csrf` 获取 token（同时设置 `skin_csrf` cookie）；
  非 GET 的 session/admin 路由必须带 `X-CSRF-Token`。iframe bridge 会自动处理。
- 错误体：宿主错误统一 `{error, message, code}`——`error` 与 `code` 同为稳定码（`internal/i18n` 命名空间），`message` 是英文兜底，中文文案由前端 `errors.<code>` 词典承担；插件返回的 JSON 原样透传。
- 所有路由必须先在 manifest `routes` 中声明，未声明即加载失败。

## 8. UI（`ui`）

v2 的 UI 采用**固定插槽 + iframe/schema 页面**，不允许第三方直接注入 Vue 组件或任意 HTML。

```json
"ui": {
  "assets": "ui/",
  "pages": [{
    "id": "notes", "path": "/ext/player-notes/notes", "area": "user",
    "nav": { "label": "Notes" },
    "render": { "type": "iframe", "src": "notes.html" },
    "perm": 0
  }],
  "slots": [{
    "id": "skinlib.detail.sidebar",
    "render": { "type": "iframe", "src": "slot.html" },
    "height": 180
  }],
  "i18n": {
    "zh-CN": { "title": "笔记", "nav.notes": "角色笔记" },
    "en": { "title": "Notes", "nav.notes": "Player notes" }
  }
}
```

- `nav.<page-id>` 用于宿主侧栏/页面标题的本地化；缺省回退 `pages[].nav.label`。
- iframe 通过 `init.locale` 收到当前语言，插件 UI 负责切换自己的文案，
  并设置 `document.documentElement.lang`；不要假设宿主会翻译 iframe 内容。

固定 slot ID（全部已接线）：`app.topbar.after`、`auth.login.after`、`auth.register.after`、
`dashboard.cards`、`texture.upload.after`、`skinlib.list.toolbar`、`skinlib.detail.sidebar`、
`profile.card.footer`、`player.card.footer`、`footer.before`。
`dashboard.cards` 在更衣间（`/user/dashboard`）最下面；`texture.upload.after` 在上传页（`/user/upload`）。
导航入口请用 page + `nav`，不再提供 `app.nav.*` slot；用户页的入口排在后台标签「接入」之后。

### 8.1 宿主表单字段（`ui.forms`）

```json
"ui": {
  "forms": {
    "texture.upload": {
      "schema": {
        "type": "object",
        "properties": {
          "source": { "type": "string", "enum": ["self", "other"], "default": "self" },
          "credit": { "type": "string", "default": "" }
        }
      }
    }
  }
}
```

- formID 固定为 `auth.register` / `texture.upload`；每插件最多 2 个，schema ≤16 KiB，顶层字段 ≤20，
  值字符串 ≤512，**禁止 `format:"secret"`**（不要在表单里收密码/密钥）。
- 宿主用 `SchemaForm` 渲染；提交值经 JSON `pluginData`（注册）或 multipart `pluginData`（上传）传入，
  由宿主按已启用插件的 schema 补默认值、拒未知键，再送 guard 与事件的 `data.pluginData`。
- 宿主不持久化表单值：插件在 guard 阶段用昵称/邮箱哈希暂存，事件里拿到 userId/hash 后落自己的集合
  （见 `signup-survey` / `texture-provenance` 示例）。
- 声明了必填字段的插件会让不带 `pluginData` 的 API 客户端注册/上传失败（400）。

- 页面落在 `/ext/<name>/<page>`；服务端只对已启用插件的已声明页面返回 SPA shell，未知路径仍 404。
- `iframe` 页面/插槽从 `/plugin-assets/<name>/...` 加载，`sandbox="allow-scripts allow-forms"`；
  **不带 `allow-same-origin`**，iframe 无法读取宿主 cookie/localStorage。
- 资产 URL 自动追加 `?v=<插件版本>`，响应头为 `Cache-Control: public, max-age=0, must-revalidate`：
  升级插件后浏览器最多做一次 304 校验即可拿到新文件，不需要清缓存；升级时**必须递增版本号**。
- iframe bridge（`postMessage`，信封 `{v:1, nonce, id, type, payload}`）：**方向不对称，
  写错会静默失效**——宿主→frame 只能用 `targetOrigin: "*"`，凡经 `'*'` 出去的 payload
  不得含凭据（所以 `init` 不带 `csrf`，宿主代发 `request` 时自己加）。
  消息目录、`init` 重入规则与 `resize`/`request` 语义见下方折叠块。
- 插件 UI 基线：只用宿主 `theme` 令牌/`var(--...)`；必须有加载/空/错误三态；
  页面型 iframe 使用 `panel` 背景、`max-width` 760（管理页 1080）与 28px 内边距；
  h2 22px / 正文 15px / 次要文字 13px；按钮提交中禁用；移动端触控目标 ≥44px；
  不加载外部字体/CDN；图片 lazy；错误文案可翻译；宿主在 iframe 8s 未 `ready` 时显示重试层。
- **主题在首帧就位，不等桥**：宿主往插件页 `</head>` 前插两段 `<style>`（主题根令牌 →
  `--plugin-*` 映射），排在插件自己的 `:root` 之后、同特异性后写者赢，第一帧就是站点配色。
  **只有令牌过来，主题的裸元素规则不过来**；插件不要把 `--plugin-*` 写成硬编码值来「固定外观」。
  完整机制见下方折叠块。
- 页面型 iframe 自带页面标题（h2），宿主不再重复渲染标题；插槽型 iframe 保持无标题。
- SSR 详情页 slot 会自动追加宿主上下文查询参数：`?tid=<id>&hash=<texture-hash>`，
  slot 页面可直接从 `location.search` 读取（见 `texture-provenance`）。
- slot 高度统一 clamp 80–600；`schema` 渲染面仍未开放，`PluginSlot` 会跳过非 iframe 声明。
- 主题 `slots` 与插件 slot 独立；主题仍是管理员信任的 CSS/JS 面。

<details>
<summary>iframe bridge 深说（方向规则成因、消息目录、init 重入、resize/request 语义）——出问题再读</summary>

- **方向不对称，写错会静默失效**：frame 被 `sandbox` 剥夺了同源身份，它的 origin 永远是 opaque（`"null"`），
  所以**宿主→frame 只能用 `targetOrigin: "*"`**——把目标写成站点自己的源，浏览器比对的是「接收方的 origin」，
  `"null"` 永远不匹配 `"https://站点"`，消息被丢弃且**不报错**（宿主侧看起来一切正常）。
  反过来 frame→宿主可以用 init 里的 `origin`，因为宿主的源是真实的。
  代价是规则：**凡经 `'*'` 出去的 payload 不得含凭据**，所以 `init` 不带 `csrf`——
  宿主在代发 `request` 时自己加 `X-CSRF-Token`，frame 从来不需要持有它。
- 宿主→frame：`init`（plugin/src/origin/path/locale/user/theme）、`theme`；`path` 是宿主当前 URL，便于 slot 识别上下文；
  `theme` 提供 `{bg,panel,border,text,muted,accent,link,danger,ok,dark,sky}`，
  `sky` 是当前天色（`day` / `dusk` / `rain` / `night`；主题包接管配色时为空串），插件页面应把它写入自己的 CSS 变量，
  不要硬编码浅色文字/透明背景（iframe 不继承宿主样式）；页面型 iframe 的背景应与宿主卡片一致（`panel`），
  输入框可用 `bg` 形成层次；
  `init` 的投递时机是「frame 文档启动」（子页重新 `ready` 一次即再投一次，插件自己 reload 亦然），
  **处理 `init` 的代码必须可重入**：列表与下拉要先清后建，别用 `appendChild` 追加——
  追加写法在宿主重投握手时会把每一项渲染两遍（官方 skin-importer 1.1.0 就中过一次）；
- `theme` 消息（2026-12-31 起）：访客切换天色时宿主再发一次颜色，payload 就是上面那个 `theme` 对象，
  iframe **不重新加载，也不会再收到 `init`**。frame 收到后重写自己的 CSS 变量即可；没处理这条消息的旧插件照常工作，
  只是颜色停在打开时那一套，刷新后才变。`theme` 只会在该文档的 `init` 之后到达；
- frame 侧收消息要核对来源，写法见 `examples/plugins/hello-ui/ui/hello.html`：`ev.source === window.parent`；
  记下 `init` 里的 `nonce` 与 `payload.origin`，之后每条消息都要 `ev.origin` 等于它、`nonce` 相同，否则丢弃；
- frame→宿主：`ready`、`resize`、`toast`、`navigate`、`confirm`、`request`。
- `resize` 的 `height` 必须是**内容高度**（不是 iframe 视口高度），并建议在 `ResizeObserver`/提交状态变化时上报；
  宿主 clamp 80–2000，页面型 iframe 不再依赖固定 420/520 高度。
- `request` 由宿主代发到该插件路由，自动带 cookie/CSRF，返回 `{status, body}`。
- iframe 的 `ready` 用 `targetOrigin: "*"` 发给宿主即可（宿主按 `ev.source` 认 frame）；上面那条方向规则同样适用于它。

</details>

<details>
<summary>主题令牌注入深说（两段 style 的顺序、取哪九个令牌、没主题时的行为）——出问题再读</summary>

**主题在首帧就位，不等桥**：插件页的 HTML 由宿主发出，宿主会往 `</head>` 之前插两段 `<style>`——
先是当前主题的**根令牌**（`<style id="skin-theme-tokens">`，从主题样式表里抽出的 `:root`/`html`
自定义属性与 `color-scheme`，`@media` 包裹原样保留），再是把它们映射到 `--plugin-*` 的一段
（`<style id="skin-plugin-theme">`）。顺序是关键：两段都排在插件自己那段 `:root{--plugin-*:…}` 之后，
同特异性下后写的赢，于是第一帧就是站点当前的配色，不再出现「默认深色一闪、随后跳成主题」。
**只有令牌过来，主题的裸元素规则不过来**——`body{background-image:…}`、`h1,h2{font-family:…}`、
`input{font-size:…}` 这类写给宿主 DOM 的选择器不会作用到插件文档上，插件的字体、排版、装饰由自己决定。
桥里的 `init.theme` 照旧发送（`dark` 判定、语言、用户态仍然只有这条路能到），
所以**插件不要把 `--plugin-*` 写成自己的硬编码值来"固定外观"**：那正是被覆盖的那一层。
要自定义，请用自己的变量名（如 `--my-thing: var(--plugin-accent)`），或在 `:root` 里带上
更高的特异性。映射取的源令牌是 `--bg --panel --border --text --muted --accent --jade --danger --ok`
（链接取 `--jade`、成功色取 `--ok`），**主题必须把这些写在 `:root`/`html` 上**——写在 `body` 上的
令牌进不了插件页，那一页会先用插件默认值、等桥到达才纠正（就是这次要消掉的那一下）。
`color-scheme` 也别自己写：注入段排在插件那段之后，主题声明了就用主题的。
这段注入只在有主题时发生：没启用主题时插件文件**一字不改**地发出。

</details>

## 9. 事件与 guard

```js
skin.events.on("player.added", function (e) { /* e.playerId/e.playerName/e.userId/e.ip */ });
skin.guards.on("user.registration.check", function (e) {
  if (blocked(e.data.email)) return { allow: false, code: "x.blocked", message: "不允许注册" };
  return { allow: true };
}, { onError: "deny", timeoutMS: 50 });
```

- 事件目录：`user.registered`、`user.logged_in`、`user.deleted`、`player.added`、`player.renamed`、
  `player.deleted`、`profile.updated`、`texture.uploaded`、`texture.deleted`。事件异步、有界队列，失败 fail-open。
- guard 目录：`user.registration.check`、`auth.login.check`、`auth.join.check`、`profile.update.check`、
  `player.rename.check`、`player.owner.check`、`texture.upload.check`、`texture.delete.check`。
  guard 同步执行，必须显式 `onError: "deny"|"allow"`；超时/异常按该策略处理。
  宿主将实际注册的拒绝范围写入数据库清单快照，只有激活事务提交成功才发布。候选包启动或迁移失败时丢弃其注册。目录缺失或实例不可用时按已提交范围返回 `plugin.guard_unavailable`，范围外的操作不受该实例影响。此快照由宿主维护，插件不能在 `plugin.json` 中指定。
  启用清单读取失败时，在重新完成发现前拒绝全部已知守卫操作。启用中的插件激活结果未明、没有可信快照或旧版只声明 `auth:guards` 时也保守拒绝。上一代的空注册表不能解除未决激活的保护。托管切换失败后须核对已提交包的身份、启用状态和拒绝范围才能恢复运行。对账后成功激活按实际注册范围执行，管理员明确停用或卸载可解除该插件的拒绝。紧急旁路开启期间暂停全部守卫。
  角色改名在事务外检查守卫，在事务内锁定角色后逐字节复核 `oldName`。名称已经改变时返回 HTTP 409（`common.conflict`），不写改名审计、不触发成功事件或 Union 通告。重试时重新检查守卫。
  角色换绑（管理员把角色转移给另一个账号）在写库前检查 `player.owner.check`；角色改名与换绑无论由玩家本人还是管理员发起都执行同一守卫，删除与改名成功后同样发出 `player.renamed` / `player.deleted` 事件（管理员操作的改名事件 `userId` 为角色归属账号，`data.oldName` 为旧名）。
- guard payload：注册 `{ip,data:{email,nickname,pluginData?}}`；登录 `{ip,data:{identifier}}`；
  资料修改 `{userId,ip,data:{nickname,email}}`；角色改名 `{userId,playerId,playerName,data:{oldName}}`；
  角色换绑 `{userId(原归属账号),playerId,playerName,ip,data:{fromUID,toUID}}`；
  上传 `{userId,type,ip,data:{filename,pluginData?}}`；
  删除 `{userId(操作者),type,hash,ip,data:{tid,force,reason}}`——`texture.delete.check` 在引用清点之前执行，
  deny 时材质行与文件都不动。
- `texture.deleted` 在事务提交且文件处置完成后才发，payload `{userId,hash,type,data:{tid}}`；
  `userId` 是执行删除的人（站长或上传者本人），不是材质所有者。
- guard 不接收密码/cookie；deny 返回通用 403（错误体带插件提供的 message/code）。
- 超管可在管理面板开启 `plugin_guards_bypass` 破窗（审计 + 横幅）；仅用于插件故障救急。

## 10. 基础 hook

```js
skin.hooks.onUserProfileFilter(fn, { timeoutMS })
skin.hooks.onTextureURLFilter(fn, { timeoutMS })
skin.hooks.onTextureUploaded(fn)
skin.hooks.onUserLifecycle(fn)
skin.hooks.onAuthPhase(fn)
skin.hooks.onAvatarFilter(fn, { timeoutMS })   // 见 §10.1
skin.log(...args)
```

返回语义：profile 返回 `{SKIN,CAPE}` 覆盖（空字符串删除、undefined 不改）；texture 返回字符串；
事件返回值忽略；所有 hook 超时/异常 fail-open。过滤器严格在 `AssembleTextures` 签名之前执行。

通过 `Manager.Bus()` 注册的 Go 钩子需响应上下文取消。调用方超时后停止等待，宿主停机时仍会等待已接纳的回调退出，再释放依赖资源。

### 10.1 头像重定向（`onAvatarFilter` + `media`）

```json
"permissions": ["media:avatar"],
"media": { "avatarHosts": ["cdn.example.com", "*.img.example.net"] }
```

```js
skin.hooks.onAvatarFilter(function (a) {  // {hash, size, threeD}
  return "https://cdn.example.com/avatar/" + a.hash + "/" + a.size + ".png";
});
```

- 仅作用于 `/avatar/*`，默认头像与 `/preview/*` 永不经过；返回 `undefined` 即回落 PNG。
- 返回 URL 必须是 HTTPS、无 userinfo、默认端口、≤2048，且 host 命中**同一插件**声明的 `media.avatarHosts`；
  否则静默回落。命中时返回 302 + `Cache-Control: public, max-age=60`。
- 注意：启用后客户端 IP 会暴露给该 CDN；预算 50ms，超时/异常 fail-open。

### 10.2 宿主内省（`skin.host`，需 `plugins:read`）

```js
var info = skin.host.info();
// {version, hookApi, capabilities:[], plugins:[{name,version,title,enabled}], slots:[]}
skin.host.hasPlugin("player-notes");
```

能力表（`capabilities`）：`host.introspect.v1`、`slots.v1`、`forms.v1`、
`avatar.filter.v1`、`bearer-auth.v1`、`binary-body.v1`、`account.v1`、`net.http.v1`、`jobs.v1`、
`login.provider.v1`。
新能力只增不改；插件应据此降级，而不是试探报错。

### 10.3 账号/角色/纹理桥（`skin.account` / `players` / `textures` / `library`）

只能在**已认证路由**内调用（session 或 bearer）；身份来自路由，JS 不能传 uid。

```js
skin.account.get() / limits()
skin.players.list() / get(pid) / create(name) / rename(pid,name) / delete(pid)
skin.players.setTexture(pid, "skin"|"cape", textureId)   // 0 = 清除
skin.textures.list() / uploadBase64(type, model, desc, b64, meta?) / importBase64(type, model, desc, b64, meta?) / importLibrary(tid)
skin.library.list({type,q,sort,page,perPage}) / get(tid)
```

- 返回 `{ok:true,data}` 或 `{ok:false,error:{code,message}}`；非认证路由返回
  `account.required`，宿主未接线返回 `account.unavailable`。
- `uploadBase64` 是普通上传：同用户重复返回 `created:false`；公共库已有同 `(type,hash)`
  时返回 `texture.duplicate_public`，`error.details` 带 `textureId/url`。
- `importBase64` 是私有导入：写入当前用户的私有纹理，跳过公共重复检查（供导入后再应用到角色）。
- `meta` 可选：`{detail, source, sourceUrl, public}`。`source` 为
  `original|derivative|repost`；**二创/转载必须提供 http(s) 的 `sourceUrl`**，否则宿主拒绝；
  `detail` 为 ≤4000 字的 Markdown（宿主统一消毒后展示）；`public` 仅 `uploadBase64` 生效。
- 权限：`account:read`、`players:read/write`、`textures:read/write`。
- 所有所有权、名称规则、数量上限、guard、事件、审计与 Union 同步由宿主
  `internal/account` 执行；插件只做映射。视图不含 email/uid。
- 示例：`launcher-api`、`skin-importer`（见 [`launcher-api.md`](launcher-api.md)）。

### 10.4 受控出站（`skin.net`，需 `net:http`）

manifest 必须声明 `net.http`：

```json
"net": {
  "http": {
    "hosts": ["api.mojang.com", "sessionserver.mojang.com", "textures.minecraft.net"],
    "allowUserHosts": true,
    "userHostPaths": ["/skinlib/list", "/skinlib/info/", "/textures/"],
    "maxBytes": 2097152,
    "timeoutMS": 4000
  }
}
```

```js
skin.net.get(url) // -> {ok:true,data:{status,contentType,bytes,bodyBase64,retryAfter}}
skin.net.post(url, { headers: {"Content-Type":"application/x-www-form-urlencoded"}, body: "..." })
// -> {ok:true,data:{status,contentType,bytes,body,bodyBase64,retryAfter}}（body 为 UTF-8 文本）
```

- 只允许 http/https、80/443、无 userinfo、无重定向、固定 UA、无 Cookie/Authorization。
- 静态 `hosts` 精确/`*.` 后缀匹配；用户提供的域名还必须命中 `userHostPaths`。
- 传输层只拨号公网 IP（拒绝 loopback/私网/链路本地/云元数据，防 DNS rebinding），
  响应受 `maxBytes` 与 `timeoutMS` 限制；每 host 2 req/s（burst 4）。
- `post` 面向 token/userinfo 交换：body ≤64 KiB 的字符串；`headers` 只接受
  `Content-Type`、`Accept`、`Authorization`（单个值 ≤2048 字节、合计 ≤8 KiB，拒绝 CRLF 与重复键）。
  不开重定向，仍受同一 host 白名单、超时与限流约束。
- 失败码：`net.invalid_url`、`net.blocked_host`、`net.blocked_redirect`、
  `net.too_large`、`net.timeout`、`net.rate_limited`、`net.unavailable`、
  `net.invalid_header`、`net.invalid_body`。
- 不要把它用于用户可控的任意目标；只在产品确实需要外部源时声明。

### 10.5 持久任务（`skin.jobs`，需 `schedule:jobs`）

manifest 声明处理器：

```json
"jobs": [{ "name": "blessing-import", "timeoutMS": 30000, "maxAttempts": 3 }]
```

```js
skin.jobs.register("blessing-import", function (job) {
  // job = {jobId, attempt, payload, cursor, cancelRequested}
  // cancelRequested 是这一步**开始时**读到的快照：长步里它不会自己变 true。
  // 想在步内感知取消，轮询 skin.jobs.cancelRequested(job.jobId)。
  // delayMS: 可选，0–60000；到点前不会被再次领取
  return { done: false, cursor: {...}, progress: 40, message: "...", delayMS: 250 };
});
skin.jobs.submit("blessing-import", {...}); // 仅 admin 路由
skin.jobs.list(1) / status(id) / cancel(id) / resume(id); // 仅 admin 路由
skin.jobs.cancelRequested(id); // 只读；job 步内也可调用（步不是 admin 路由）
```

- 任务持久化在 `host_jobs`。生产 worker 每次认领的租约为 90 秒，单步执行预算最多 30 秒。未完成的任务保存 `cursor/progress` 后主动释放租约，达到调度时间即可继续。worker 崩溃后，其他 worker 可在租约过期后从已保存的游标续跑。
- **一个 step 只做少量上游请求**：`net.http` 默认每 host 4 次/秒窗口，把整页（list + 每项 info/texture）
  塞进一个 step 会触发 `net.rate_limited`。用 `delayMS` 拉开步距，长任务拆成多条记录级 step。
- 每个 step 在插件专属 job VM 中执行（不占请求 VM 锁）；超时/异常按 `maxAttempts` 退避重试。
- VM 排队、嵌套 Guard、结果转换中的账号、网络和存储调用，以及 Union 队列拒收时的同步失败审计共用调用方预算。纹理咨询锁释放只使用部分剩余预算，无法确认释放时丢弃连接。JS 中断无法强制终止原生文件操作或不响应取消的驱动，超时也不会撤销已提交的变更，重试须考虑幂等性。
- 释放 VM 前，宿主将路由响应和过滤器、Guard、任务结果转换为独立数据。执行前 VM 被替换不消耗重试次数。缺少处理函数的任务会暂停并记录原因，重新安装或启用提供该函数的版本后继续。优雅停机时先排空在途插件任务，再关闭 Union 出站队列，两者共用停机期限。
- 取消在 step 之间生效（含排队中的任务）；`cancel` 后任务状态为 `cancelling/cancelled`，`resume` 可重新排队。
  **一个正在跑的长步不会被中断**——步内要感知取消就轮询 `skin.jobs.cancelRequested(jobId)`，
  看到 true 收尾退出即可。细节见下方折叠块。
- 仅管理员可提交/查看/取消/恢复；任务载荷与进度不对普通用户开放。

<details>
<summary>取消语义深说（为什么长步不会被打断、cancelRequested 的兼容写法）——出问题再读</summary>

一个正在跑的长步不会被中断——宿主不能打断 Go 侧的 VM 调用，所以步内只能自己去看：
轮询 `skin.jobs.cancelRequested(jobId)`（本插件的 job 才返回 true，别人的 job 报 `jobs.not_found`），
看到 true 就把手上的一步收尾并 `return {done:true, ...}` 或带着 cursor 退出，下一步宿主就不再领取。
这是 `jobs.v1` 上的**加法**方法：老宿主没有它，跨宿主插件请先
`typeof skin.jobs.cancelRequested === 'function'` 再调用，不要指望它一定在。

</details>

### 10.6 第三方登录 Provider（`skin.login`，需 `login:provider`）

核心**不内置任何第三方登录提供商**；每个提供商由一个声明 `login` 块的插件提供。
安全相关的每一步都由宿主完成——state、PKCE（S256）、回调校验、单次消费、身份解析、
注册规则、绑定、两步验证、会话与审计——插件只做两件事：拼授权地址、拿 code 换身份。

manifest：

```json
{
  "permissions": ["login:provider", "net:http"],
  "login": { "providers": [{ "id": "acme", "label": "Acme SSO" }] },
  "net": { "http": { "hosts": ["idp.example.com", "api.idp.example.com"], "maxBytes": 65536, "timeoutMS": 5000 } }
}
```

- `login` 与 `login:provider` 必须成对出现；`providers` 1–8 个，`id` 匹配
  `^[a-z0-9][a-z0-9_-]{0,31}$` 且同插件内唯一，`label` 1–32 字（按字符计）。
- 入口脚本必须为 manifest 声明的每个 id 调用 `skin.login.provider`，缺一个即加载失败。

```js
skin.login.provider("acme", {
  authorize: function (input) {
    // input = {state, codeChallenge, codeChallengeMethod: "S256", redirectUri, intent: "login"|"link"}
    // 返回要跳转的授权地址（字符串）
    return "https://idp.example.com/authorize?response_type=code"
      + "&client_id=" + skin.config.get("client_id")
      + "&redirect_uri=" + encodeURIComponent(input.redirectUri)
      + "&state=" + encodeURIComponent(input.state)
      + "&code_challenge=" + encodeURIComponent(input.codeChallenge)
      + "&code_challenge_method=" + input.codeChallengeMethod;
  },
  exchange: function (input) {
    // input = {code, state, redirectUri, codeVerifier}
    // 用 skin.net.post 换 token 与 userinfo，再只返回身份字段
    var res = skin.net.post("https://idp.example.com/token", {
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: "grant_type=authorization_code&code=" + encodeURIComponent(input.code)
        + "&redirect_uri=" + encodeURIComponent(input.redirectUri)
        + "&code_verifier=" + encodeURIComponent(input.codeVerifier)
        + "&client_id=" + skin.config.get("client_id")
        + "&client_secret=" + skin.config.get("client_secret")
    });
    // ...解析 res.data.body 并读取 userinfo...
    return { subject: "12345", email: "player@example.com", emailVerified: true, displayName: "Player" };
  }
});
```

宿主契约：

- 回调地址固定为 `{siteurl}/api/v1/auth/external/{plugin}/{provider}/callback`，
  由宿主交给 `authorize` 的 `redirectUri`，不要自己拼。
- `authorize` 返回值必须是合法 URL：`https`（本地开发允许 `http://localhost` / `http://127.0.0.1`），
  无 userinfo，≤4096 字符；超时 5 秒。
- `exchange` 返回值必须是对象：`subject` 必填且匹配 `^[\x21-\x7e]{1,255}$`；
  `email` 可选（trim+小写；格式非法或超 255 视为无）；`emailVerified` 可选布尔
  （给了非布尔值判身份无效）；`displayName` ≤255 字；其它字段忽略。超时 10 秒。
- 同一插件的 VM 是串行的：一次慢 `exchange` 会阻塞该插件的其它插件调用直到超时。
- 核心保证（插件不必也不应重复实现）：state 为 64 位十六进制、10 分钟有效、与
  `skin_ext_state` HttpOnly 同站 cookie 绑定且单次消费；PKCE verifier 加密存储；
  回调校验 state cookie、过期、插件/提供商一致；**绝不按邮箱自动绑定已有账号**
  （邮箱已被占用 → `external.email_conflict`）；注册受邀请码、邮箱必填、同 IP 注册上限与
  `user.registration.check` guard 约束；封禁与 `auth.login.check` guard 照常生效；
  开启 TOTP 的账号仍需第二步验证码；绑定（`intent=link`）需要已登录且 10 分钟内通过过密码复核；
  解绑最后一个登录方式会被拒绝；插件卸载会删除该插件的全部绑定与待处理 state；
  停用插件只隐藏入口、保留绑定；日志只记插件/提供商/阶段/结果/耗时，不记回调 query、
  code、state 或邮箱。
- 通过第三方首次登录创建的账号没有密码（`password_algo='none'`，密码登录不可用），
  用户可在「忘记密码」里设置密码后再用密码登录。
- 不要把 `emailVerified` 未确认的邮箱当作已验证；`client_secret` 等密钥用配置 schema
  的 `format: "secret"` 保存；始终把 `state`/`codeChallenge`/`codeVerifier` 当作不透明字符串透传。

## 11. 示例与官方插件

主仓库只保留三个最小夹具（供文档与测试）：

- `examples/plugins/hello-world`：零权限日志；
- `examples/plugins/hello-ui`：iframe 页面 + slot；
- `examples/plugins/jobs-fixture`：`schedule:jobs` 的最小夹具。它不联网、不写数据，
  把 12 个 step 烧在 job VM 里，只为让面板的「任务队列」页在本地机器上出现一条
  真的 running 行——取消与恢复是这页存在的理由，而真实声明 jobs 的官方插件都要
  访问上游，无法在没有外网的 rig 上造出可取消的任务。

完整官方插件（12 个：config-greeter / nav-links / player-notes / texture-cdn /
lifecycle-log / signup-guard / texture-provenance / signup-survey / avatar-cdn /
name-policy / launcher-api / skin-importer）的源码与签名市场在独立公开仓库：
&lt;https://github.com/YimingZhanshen/skin-nexus-plugins&gt;。

投稿流程：插件仓库提 PR → CI `skin-plugin lint`（无密钥）→ 维护者评审合并 →
CI 环境密钥签名并更新 registry/Pages → 主站市场 10 分钟内可见。
下载/复制插件目录到 `<data>/plugins/` 仍可在无市场环境手工装载（需在面板重载才会被扫到）。

## 12. 非目标与边界

逐版本的能力增量记在 [CHANGELOG.md](CHANGELOG.md)，本篇只描述当前契约，不维护历史。

- **不做**：插件直接访问数据库/宿主表/任意文件系统/任意网络；不允许第三方 Vue/Twig/HTML 注入主 SPA。
- **兼容策略**：项目尚无存量第三方生态，只维护 `hookApi: 2`；不提供旧版/blessing 插件兼容层。
- **单市场源**：宿主只验一个钉死的 keyring，不做多 registry 聚合与信任链发现。
- **主题与插件分面**：主题包（CSS/JS 外观）见 [theme-spec.md](theme-spec.md)，不走插件 manifest 与能力体系。

## 13. 给 AI 的提示词模板

> 为 SkinNexus 插件宿主 v2 写一个插件：目录 `<name>/` 含 `plugin.json`（必要时加 `ui/` 与 `index.js`）。
> 约束：`hookApi=2`；只声明必需权限（config / store:kv / store:docs / ui:forms / media:avatar /
> http:routes:session / net:http / schedule:jobs 等）；数据只用 `skin.store`，配置只用 `skin.config`，
> 路由必须与 manifest `routes` 完全一致；外部请求只能走 `skin.net.get` / `skin.net.post` 并在 manifest `net.http` 声明 host/path；
> 第三方登录只能通过 `login.providers` + `skin.login.provider(id, {authorize, exchange})` 提供，核心负责 state/PKCE/回调/账号规则，不得自行按邮箱绑定账号；
> 长任务只能用 `skin.jobs` 的 step + cursor，不得把循环爬取塞进一次请求；UI 页面/插槽用 iframe + postMessage bridge，表单字段用 `ui.forms`（不收集密码/密钥）；
> guard 必须显式 `onError`；头像外链 host 必须写进 `media.avatarHosts`；
> 过滤器/事件 fail-open，不改变 Yggdrasil 的 204/错误体/签名顺序。产物需通过 manifest 校验并在管理面板启用。
