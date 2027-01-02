---
description: "Docker Compose 部署 SkinNexus 的完整手册：quickstart、环境变量、启动验收、升级备份、服务器接入运维、Nginx 反代与宝塔、排错表。"
---

# SkinNexus 部署手册（Docker 优先）

> 推荐所有站长用 **Docker Compose** 部署：升级只换容器、数据卷零丢失、免装运行时，
> 且 GitHub Actions 每次 push main 都会自动构建生产镜像推到 GHCR，部署机**只拉不编**。
> 从老站迁数据见 [migration.md](migration.md)；源码构建细节见 [build.md](build.md)。

**本手册怎么读**：只想快点跑起来 → 抄 [§2.1](#_2-1-准备-compose-文件) 的 quickstart 四行 `.env` 就够；
接外部库/调参数 → [§2.2](#_2-2-选择数据库-同一份文件二选一) + [§2.3](#_2-3-环境变量)（全量变量表）；
出问题 → [§2.7](#_2-7-日志与排错) 排错表；反代/CDN → [§三](#三、nginx-反代-前置-https-证书)；
老站迁数据 → [§四](#四、从老站迁移)；无 Docker → [§五](#五、备选-源码构建-systemd-无-docker-环境)。
表里放不下的深说（为什么这么设计、踩过的坑）都收进折叠块，**可以先不读**。

| 章节 | 内容 |
|---|---|
| [一](#一、部署方式选择) 部署方式 | Docker Compose（推荐）还是裸二进制 |
| [二](#二、docker-compose-部署-主线) Compose 主线 | 准备 → 选库 → 环境变量 → 启动验收 → 升级 → 备份 → 排错 → 宝塔 |
| [服务器接入](#服务器接入模块控制面可信验证链可选代理与治理加固已实现默认关闭真源在管理-站点设置) | 服主门户、按服验证、可选代理、监控与恢复 |
| [三](#三、nginx-反代-前置-https-证书) 反代与 CDN | Nginx 必传头、安全头/CORS 归属、宝塔 WAF 跨域坑、CDN 真实 IP |
| [四](#四、从老站迁移) 迁移 | Docker 下的 migrate 入口（详见 migration.md） |
| [五](#五、备选-源码构建-systemd-无-docker-环境) 源码 + systemd | 无 Docker 环境的完整单元示例 |
| [六](#六、运维周期检查) 运维周期 | 自检清单、依赖更新节奏、季度 15 分钟自检 |

## 一、部署方式选择

| 方式 | 适合 | 说明 |
|---|---|---|
| **A. Docker Compose（推荐）** | 绝大多数站长 | 拉镜像 → 改环境变量 → `up -d`；升级 `pull && up -d`；内置 MySQL 可选。机器上是宝塔面板的话走同一套，见 §2.8 |
| B. 源码构建 + systemd | 无 Docker 的主机（如已有主机面板/内网机） | 单二进制 + web/dist，见 §五 |

## 二、Docker Compose 部署（主线）

### 2.1 准备 compose 文件

**零编辑快速开始**：仓库根的 [`docker-compose.quickstart.yml`](../docker-compose.quickstart.yml)
把所有必填值改为 `.env` 插值，新站无需改文件：

```bash
mkdir skin-nexus && cd skin-nexus
curl -fsSLO https://raw.githubusercontent.com/YimingZhanshen/skin-nexus/main/docker-compose.quickstart.yml
cat > .env <<EOF
SKIN_BASE_URL=https://skin.example.com
SKIN_DB_PASSWORD=$(openssl rand -hex 16)
SKIN_DB_ROOT_PASSWORD=$(openssl rand -hex 16)
SKIN_ADMIN_TOKEN=$(openssl rand -hex 32)
EOF
docker compose -f docker-compose.quickstart.yml up -d
```

需要外部 MySQL、固定镜像 tag 或反代细节时，继续用下面的成品
[`docker-compose.yml`](../docker-compose.yml)：

```bash
mkdir -p /opt/skin-nexus && cd /opt/skin-nexus
# 从仓库复制 docker-compose.yml 后编辑环境变量（见 2.2）
```

镜像来源（compose 默认第一行）：

```yaml
image: ghcr.io/yimingzhanshen/skin-nexus:latest   # CI 自动构建，部署机只拉不编
# 需要固定版本时改用 :sha-<commit> 标签，回滚=改回旧 sha 再 up -d
# 离线/内网环境可源码构建：把 image 行改回 build: . 后 docker compose up -d --build
```

- `:latest` = main 分支最近一次构建；`:sha-<commit>` 为 40 位完整 commit sha，
  **只有 CI 构建过的 commit 有镜像**（一次 push 多个 commit 时只有 push 的 HEAD 有）。
  可用镜像清单：GitHub 仓库 Packages 页，或 `docker buildx imagetools inspect ghcr.io/yimingzhanshen/skin-nexus`。
- 首次部署前确认 GHCR 包为 **public**（匿名可 pull）；若包是 private，
  先 `docker login ghcr.io`（PAT 带 `read:packages`）再 `docker compose pull`。
- `pull_policy: always` 需要支持该字段的 Docker Compose v2（compose v1 不识别）；
  不确定时升级前手动 `docker compose pull` 即可绕过。

### 2.2 选择数据库（同一份文件二选一）

`SKIN_DATABASE_DSN` 的前缀决定用哪种数据库，不另设开关：不带前缀是
`user:pass@tcp(host)/db` 形式的 MySQL/MariaDB DSN（历史默认，老部署不用改），
`sqlite:` 前缀是本机文件库，`postgres://` / `postgresql://` 前缀是 PostgreSQL。
建表 DDL 按引擎分三套（`migrations/mysql|sqlite|postgres/`），启动时按连接自己
那套走，`schema_migrations` 里记录本库由哪棵树迁移——把 SQLite 的连接指向一个
MySQL 建好的库会直接拒绝启动，而不是半途改坏表。

| 引擎 | DSN 写法 | 适合谁 | 要知道的事 |
| --- | --- | --- | --- |
| MySQL 5.7 / 8.0 | `skin:PASS@tcp(127.0.0.1:3306)/skin_nexus?parseTime=true&charset=utf8mb4` | 多进程、要备份与并发的站 | 必须带 `parseTime=true`（缺失直接启动失败，连接层也会强制补上） |
| MariaDB 10.11 / 11.4 | 同上（走 MySQL 线协议与同一个 driver） | 已有 MariaDB 的宿主机 | 与 MySQL 同一条 DSN 形状，无需前缀 |
| SQLite | `sqlite:/var/lib/skin-nexus/skin.db` | 单人小站、面板单机、想少一个容器 | 文件须落在持久卷上；库为 WAL + `busy_timeout=5000`，写者排队；一个进程持有连接池，别用第二个进程同时写 |
| PostgreSQL 14+ | `postgres://skin:PASS@127.0.0.1:5432/skin_nexus?sslmode=disable` | 已有 PG 的站 | 时间列是 `TIMESTAMPTZ`；从老站导入后序列会自动对齐（显式 id 导入是 PG 唯一需要额外处理的地方） |

**模式 1：内置 MySQL（默认，全新站点最省心；镜像为 `mysql:8.0`，需要 5.7 请走模式 2 外部库）**

保留 `db` 服务与 `depends_on` 不动，共改 **3 处数据库密码占位 + 1 个管理 token**：

```yaml
db:
  environment:
    MYSQL_DATABASE: skin_nexus
    MYSQL_USER: skin
    MYSQL_PASSWORD: CHANGE_ME          # <- 改掉（①）
    MYSQL_ROOT_PASSWORD: CHANGE_ME_ROOT # <- 改掉（②）
```

③ `SKIN_DATABASE_DSN` 里的 `CHANGE_ME` **必须与 ① MYSQL_PASSWORD 一致**（漏改 → access denied →
容器反复重启）；④ `SKIN_ADMIN_TOKEN` 按 §2.3 生成。即 compose 里共动 4 处。

**模式 2：外部 MySQL（已有老 blessing 库 / 迁移目标库 / 主机面板环境的库）**

注释掉 `db` 服务与 `depends_on`，把 DSN 指向外部库：

```yaml
environment:
  SKIN_DATABASE_DSN: 'skin:PASS@tcp(127.0.0.1:3306)/skin_nexus?parseTime=true&charset=utf8mb4'
# 容器要访问宿主机上的外部 MySQL（宿主机 127.0.0.1:3306）时，二选一：
#   network_mode: host        # 整容器走主机网络（此时 ports 段删除；SKIN_LISTEN 建议 127.0.0.1:8080）
#   或 DSN 用宿主机内网 IP / docker 网桥网段（172.17.0.1）
```

外部库 MySQL 5.7 / 8.0 均可（5.7.44 实测通过）；MariaDB、SQLite、PostgreSQL 见
上面的引擎表，DSN 前缀即选择。空库启动时 `SKIN_AUTO_MIGRATE=true`
自动建表，随后首访站点进 `/setup` 安装向导（建管理员 / 站点名 / 皮肤域）。
向导要填安装令牌（见 §2.3 的 `SKIN_SETUP_TOKEN`）：容器一对外暴露就有人能提交这张表单，令牌把「谁先提交谁当超管」这段窗口关上。

用 SQLite 时没有外部数据库要装，也没有 `db` 服务：把 `SKIN_DATABASE_DSN` 写成
`sqlite:/绝对路径/skin.db`，并让该路径落在持久卷（compose 里挂一个卷进去即可），
注释掉 `db` 服务与 `depends_on`。数据量到几十万像素级别、或需要多个进程同时写
时，换 MySQL/PostgreSQL。

### 2.3 环境变量

取值优先级三层：**显式 env（compose / systemd / shell）＞ 镜像内 `ENV` 默认（`Dockerfile`）＞
源码默认（`server/internal/config/config.go`）**。因此下表「默认」列同时给出两个数：源码默认只对
源码构建 + systemd 生效，Docker 部署看到的是镜像内值。

**新站最少四个值就能起来**：`SKIN_BASE_URL`、`SKIN_DB_PASSWORD`、`SKIN_DB_ROOT_PASSWORD`、
`SKIN_ADMIN_TOKEN`——§2.1 的 quickstart 写的就是这四个，其余全部有默认。README 的快速开始
还多写一行 `SKIN_SETUP_TOKEN`：那是给安装向导的窗口再加一把锁，不设也能起（启动时随机生成
并打进日志）。下面每张表的「必填性」列按这五档标：

| 必填性 | 含义 |
|---|---|
| 必填 | 照 §2.1 的 quickstart 部署时不设就拒绝启动（compose 的 `:?` 守卫拦下）。共四项：站点地址、两个库口令与无 Cookie 机器 API 管理令牌；站点地址这项在装好之后由面板 `site_url` 接管 |
| 分模式必填 | 内置库保持默认即可，接外部库必须改 |
| 面板真源 | 面板里已能设置；env 只在新站首次启动时当默认值，之后可以整行不写 |
| 可选 | 有合理默认，不改也能跑（含只有 env 能设的目录、密钥、市场地址等） |

**已经跑起来的站要改设置，去面板改，别改 `.env`**：面板保存的那份是真源，env 里同名变量
只在新站首次启动时兜底，改它不会覆盖面板已存的值——SMTP 五项、站点名、皮肤域、限流阈值、
联盟参数都属于这一类，老站的 `.env` 因此可以很短。

**反过来也要知道：`.env` 里写了键，容器不一定看得见。** compose 的 `.env` 只做变量插值，
app 进程能看到哪些变量，取决于 compose 文件里 `environment:` 段列了什么。仓库的两份示例
都已把 `SKIN_CSP_SCRIPT_EXTRA_SOURCES` / `SKIN_CSP_CONNECT_EXTRA_SOURCES` 透传出来；
自己维护 compose 的话，光在 `.env` 里加这两行不会进容器，`environment:` 段也得补上——
这是「明明改了 `.env`，响应头却一字没变」的头号原因（改完要 `docker compose up -d`
重建容器，只 `pull` 不重建同样不生效）。

**必改三项**

| 变量 | 必填性 | 说明 |
|---|---|---|
| `SKIN_BASE_URL` | 必填 | 站点公开地址，如 `https://skin.example.com`，也是面板 `site_url` 为空时的回退。**建议在首次 `up -d` 前定成最终访问地址**：签名密钥与已分发的材质地址不会随改地址而失效，但地址一变，新旧材质 URL 会同时存在。纹理 URL 与页面链接在**启动时**解析一次（option `site_url` → 本 env），改面板值要重启才全量生效；`SKIN_OIDC_ISSUER` 默认跟本 env、不跟 `site_url`。ALI 响应头与此无关（按请求 Host + `X-Forwarded-Proto` 现算）。安装向导写的就是面板 `site_url`（早于本版本的向导写的是 `base_url`，它仍夹在 `site_url` 与本 env 之间生效，见 migration.md） |
| `SKIN_DATABASE_DSN` | 分模式必填 | 外部库模式必改；内置库模式保持默认。前缀决定引擎（见 §2.2），MySQL/MariaDB 形式**必须带 `parseTime=true`**（缺失直接启动失败） |
| `SKIN_ADMIN_TOKEN` | 必填 | `openssl rand -hex 32` 生成；机器/API 调用管理接口的回退凭据（管理面板本身用管理员账号登录即可，无需此 token）。**这一项「必填」是 quickstart 的 `:?` 守卫要求的**，程序本身允许留空 = 机器 token 通道关闭；用主 `docker-compose.yml` 的话它是 `CHANGE_ME` 占位，不改也能起 |

其余变量**默认值即可跑通**，逐项列全（与代码逐条对齐；条数不写在这里，`check-docs` 会双向比对环境变量集合，写死的数字只会漂）：

**监听与运行标签**

| 变量 | 必填性 | 默认（源码 / 镜像内） | 说明 |
|---|---|---|---|
| `SKIN_LISTEN` | 可选 | `:8080` / `:8080` | 进程监听地址，**保持 `:8080` 即可**，改值见表下注 |
| `SKIN_ENV` | 可选 | `production` / `production` | 部署环境标签（production/demo/staging…），仅用于管理面板「运行状态」展示，不改变行为 |
| `SKIN_METRICS` | 可选 | 关 | 打开 `GET /metrics`（Prometheus 文本格式：请求数、任务队列、上传、联盟验签失败、进程 uptime）。**默认关（关闭时该路径直接回 404）**——指标里有路由基数与错误计数，等于把站点结构告诉能连到端口的人；只在反代/防火墙已经挡住、或只想给本机采集器用时打开（`1`/`true`） |

> `SKIN_LISTEN` 改值注意：bridge 网络下不要改成 `127.0.0.1:8080`（进程只绑容器环回 → 端口映射
> connection refused，而 healthcheck 仍报 healthy，极难排查）；反代场景想只对本机开放就改 ports
> 绑定为 `127.0.0.1:8080:8080`；仅 `network_mode: host` 时才建议 `127.0.0.1:8080`。镜像 HEALTHCHECK
> 固定探 `127.0.0.1:8080`，改端口需同步改 healthcheck。

**站点标识与注册门**（大多可在「管理 → 站点设置」改，优先级见 §2.3 末）

| 变量 | 必填性 | 默认 | 说明 |
|---|---|---|---|
| `SKIN_SITE_NAME` | 面板真源 | `SkinNexus` | 站点名（面板可改） |
| `SKIN_TRUSTED_PROXIES` | 可选 | 空（= loopback + RFC1918 全信任） | 哪些对端可以声称 `X-Forwarded-For`，逗号分隔 CIDR。**是替换不是追加**：同机 nginx 要把 `127.0.0.1/32,::1/128` 一起列上；写错直接启动失败。**CDN 场景不设本变量**，改开面板「安全与限流 → CDN 加速开关」（§三） |
| `SKIN_CSP_SCRIPT_EXTRA_SOURCES` | 可选 | 空（脚本只允许本站） | 第三方脚本域名追加进 CSP `script-src`，逗号分隔。面板贴 GTM / Clarity 统计代码时**必须**设。只收 `https://host` 形态（可带端口、`*.` 通配）；带路径、空格、引号、分号**直接启动失败**。compose 部署还要在 `environment:` 段透传本键 |
| `SKIN_CSP_CONNECT_EXTRA_SOURCES` | 可选 | 空 | 同上，追加进 `connect-src`。**只放脚本源不够**：Clarity 用 fetch 上报，不放行 `https://www.clarity.ms` 就会「脚本加载了但收不到数据」 |
| `SKIN_SETUP_TOKEN` | 可选 | 空（每次启动随机生成并打日志） | 安装向导的一次性令牌；留空 = 随机值打在启动日志里，自己设 = 跨重启不变。填错只回 403，站点初始化后不再起作用 |
| `SKIN_SERVER_NAME` | 面板真源 | `SkinNexus` | Yggdrasil 元数据里的服务器显示名（面板可改） |
| `SKIN_SKIN_DOMAINS` | 面板真源 | 空 | 皮肤域白名单，逗号分隔；不接联盟填本站域名，接入 MUA Union 以联盟公布清单为准（改动会破坏联盟互认） |
| `SKIN_INVITE_REQUIRED` | 面板真源 | `false` | 注册强制邀请码（等价老站必填语义） |
| `SKIN_REQUIRE_VERIFICATION` | 面板真源 | `false` | 邮箱验证门（面板可热切），**2026-11-12 起同时管两侧**：Minecraft 进服与网页身份操作一起拦，公开浏览不受影响；**permission=2 超管豁免**（发信坏了总得有人能修）。开之前先看部署自检的「邮箱验证门」一行；**迁移站先配好发信、留足宽限期再开**（导进来的老账号默认全未验证） |
| `SKIN_INDEXNOW_ENABLED` | 面板真源 | `false` | IndexNow 收录通知开关（立即生效）。**默认关——开启等于把站点 URL 提交给微软 Bing 收录**：材质发布/删除/改公开性时提交 `/skinlib/{id}`（每批 ≤10），并对外提供 `/{密钥}.txt` 校验文件。**提交先落台账再发送**：失败按退避（1 分钟 → 5 分钟 → 30 分钟 → 2 小时 → 6 小时）自动重试，5 次仍失败标终态 `failed`，后台每 90 秒扫一次到期记录；已接受的记录保留 90 天后清理（待提交/失败保留供排查）。面板「站点设置 → 搜索引擎收录」组展示已接受/待提交/失败计数、最近 10 条记录（状态、URL、尝试次数、HTTP、下次重试或更新时间、错误）与「重试失败记录」按钮（把失败行重置为待提交并立即尝试；开关关闭时不写账不发送，接口回 409）。「立即推送现有公开页面」动作：任意管理员会话一次性提交首页、`/skinlib` 与最多 5000 个公开详情页（单飞防连点，审计 `indexnow_manual_push`；同样先落账）。事件与手动推送的 URL 均带 `?hl=zh-CN`，与 sitemap/canonical 对齐 |
| `SKIN_INDEXNOW_KEY` | 环境变量 | 空 | IndexNow 校验密钥（8-128 位 `[a-zA-Z0-9-_]`）。留空或格式非法 = 不发送、校验文件不出门 |

<details>
<summary>上面五项的深说（信任边界 / CSP 细节 / 向导令牌的随机源 / 验证门行为）——可以先不读</summary>

- **`SKIN_TRUSTED_PROXIES` 列错的代价**：只按「我的反代是 Cloudflare」列 CF 公网段而真实对端是本机，
  `clientIP()` 会退回对端地址、每个访客塌成同一个 IP——注册每 IP 上限第三个人就被挡，认证/找回密码/
  邮箱验证那几只 `ip:` 限流桶全站共用一个，审计与 `users.ip` 一律记成对端地址。
- **`SKIN_CSP_*` 的值校验**：分号是 CSP 的分隔符，一个不叫「源」的值等于替我们往响应头里写别的指令，
  所以这类值拒绝启动而不是静默忽略。例：`https://www.googletagmanager.com,https://www.clarity.ms`。
  GTM 的 `gcollect` 走图片请求（`img-src` 本来就放行 https），通常不用加 connect 源。
  启动日志会打印实际放行了哪些源，改完 grep `csp:` 这一行确认生效。
- **「明明改了 .env，响应头一字没变」的头号原因**：compose 的 `.env` 只做变量插值，
  app 看得到哪些变量取决于 `environment:` 段列了什么——自己维护 compose 的话两处都要写，
  改完还得 `docker compose up -d` 重建容器（只 `pull` 不重建同样不生效）。
- **`SKIN_SETUP_TOKEN` 的另一面**：随机源不可用时（`crypto/rand` 失败）既没有你的令牌也没有随机令牌，
  向导是**裸开的**，唯一提示是启动日志里 `setup: WARNING the install wizard is unguarded`——
  站点暴露出去之前先 grep 这一行；自己设 `SKIN_SETUP_TOKEN` 就不依赖随机源。空库时 `/api/v1/setup`
  谁先提交谁当超管，这一步要一个只有运维者拿得到的值。
- **`SKIN_REQUIRE_VERIFICATION` 的完整行为**：开启后注册必须填邮箱（服务端与注册表单都要求），
  账号建好自动发验证链接；宽限期由面板 `email_verify_grace_days` 决定（默认 0=立即执行）。
  拦截面覆盖用户中心、上传、衣柜、角色、举报、通知、管理面板（返回 `auth.email_verify_required`）。
  旧版本向导留下的 `base_url` 夹在 `site_url` 与 `SKIN_BASE_URL` 之间生效（见 migration.md）。

</details>

**认证、限流与正版兜底**

| 变量 | 必填性 | 默认 | 说明 |
|---|---|---|---|
| `SKIN_RATE_LIMIT_AUTH` | 面板真源 | `120` | 认证接口限流：每 IP 10 分钟滑动窗口内的请求数 |
| `SKIN_LOGIN_FAIL_LIMIT` | 面板真源 | `5` | 连续登录失败锁定次数 |
| `SKIN_MOJANG_FALLBACK` | 面板真源 | `1`（开） | profile/hasJoined 本地未命中时向 Mojang 官方 sessionserver 发站外查询兜底；不希望站外请求就设 `0`（面板可热切） |

**SMTP 找回密码邮件流**（未配置时注册/找回不提供邮箱通道；面板「站点设置」同样可配）

| 变量 | 必填性 | 默认 | 说明 |
|---|---|---|---|
| `SKIN_SMTP_HOST` | 面板真源 | 无 | SMTP 服务器地址 |
| `SKIN_SMTP_PORT` | 面板真源 | `465` | SMTP 端口（465 = TLS） |
| `SKIN_SMTP_USER` | 面板真源 | 无 | SMTP 账号 |
| `SKIN_SMTP_PASS` | 面板真源 | 无 | SMTP 口令（凭据，只走 env） |
| `SKIN_SMTP_FROM` | 面板真源 | 无 | 发件地址；可写 `Name <a@b.c>`。留空时信封用 SMTP 账号、显示名缺省站点名 |

**邮件投递（SPF / DMARC / DKIM）**

信发得出去不等于进得了收件箱。收件方会查发件域的 DNS 记录，缺记录是邮件进垃圾箱最常见的原因：

- **SPF**：发件域 TXT 记录里的 `v=spf1`，把本站 SMTP 服务器包含进去（企业邮/腾讯企业邮按后台给出的 include 值抄）。
- **DMARC**：`_dmarc.<发件域>` 的 TXT 记录里的 `v=DMARC1`；建议先 `p=none` 观察再收紧。
- **DKIM**：必须在邮件服务商后台开启并拿到 selector 后抄 DNS 记录。selector 各家不同，本站**不代查**（猜 selector 等于编结论）。

面板「运行状态 → 部署自检」的「邮件域名解析（SPF / DMARC）」一行会只读查询这两条 TXT（每次 3s 上限）：缺记录报「check」并给出补法；查询超时/失败也报「check」但明说「不代表记录不存在」——读不到不等于没有。该行永不报「broken」：缺 DNS 记录影响投递，不弄坏站点。

这一项**直问公共 DNS（223.5.5.5，1.1.1.1 兜底）**，不走系统 resolver：云主机的 VPC 内网 DNS 可能缓存陈旧（实测阿里云 100.100.2.x 在 SPF 添加后仍长时间返回旧 RRset，TTL 钳在 10s 内容不刷新），而收件方查的是公共 DNS。若你的部署禁止出站访问公共 DNS，这一项会报「没读到结果」而不是误报「没有记录」。

信件本身：三封信（找回密码 / 邮箱验证 / 面板测试信）跟随触发请求的语言，HTML + 纯文本双份；色带与按钮跟当前主题的 accent，正文恒定浅底深字（邮件客户端剥样式且暗色反转不可控）。已发出的信是快照，之后换主题不会改旧信。测试信正文带一份不含凭据的配置摘要，并写明它证明什么、不证明什么。

**启动器免密登录（yggc / OIDC）**

| 变量 | 必填性 | 默认（源码 / 镜像内） | 说明 |
|---|---|---|---|
| `SKIN_OIDC_ENABLED` | 可选 | `false` | 打开 OIDC 端点与发现文档 |
| `SKIN_OIDC_ISSUER` | 可选 | 跟 `SKIN_BASE_URL` | issuer；只对显式值生效 |
| `SKIN_OIDC_SIGN_KEY` | 可选 | `<data>/oidc-key.pem` / `/data/oidc-key.pem` | OIDC JWT 签名私钥，**需备份** |
| `SKIN_OIDC_SHARED_CLIENT_ID` | 可选 | `2` | 站内共享 OAuth client id，一般不动 |

> 升级提示：本版本对 access token 启用了 audience 校验。升级前签发的 access token 会失效，启动器用 refresh token 换新即可（refresh token 是不透明库表记录，不受影响）；用户无需重新登录。

> OIDC 授权按角色绑定：经 `/api/yggdrasil` 使用的 OAuth access token 必须同时带 `Yggdrasil.Server.Join` 与 `Yggdrasil.PlayerProfiles.Select`，`join` 拒绝未绑定角色或绑定角色已删除的令牌；`refresh` 不能把已绑定令牌改绑到其他角色。设备码审批对多角色账号要求在 `/device` 页选择角色（单角色自动绑定，无角色拒绝）。在面板或玩家自助删除角色，会在同一事务吊销绑定该角色的 OIDC access/refresh 授权，对应启动器需要重新登录选角；其他角色授权不受影响。升级无需数据迁移，legacy Yggdrasil 密码登录与 `ygg_tokens` 行为不变。

**MUA Union 联盟模块**（真源在「管理 → 站点设置」；env 仅作首次初始值 / 面板为空时回退）

| 变量 | 必填性 | 默认（源码 / 镜像内） | 说明 |
|---|---|---|---|
| `SKIN_UNION_ENABLED` | 面板真源 | `false` | 联盟总开关；关 = 零路由零表面。面板另有 `union_enabled` 开关（面板与 env 的键集不是一一对应，面板多了两项签名密钥的公开侧，env 多了两个公钥/来源文件路径） |
| `SKIN_UNION_API_ROOT` | 面板真源 | `https://skin.mualliance.ltd/api/union` | 联盟 hub API 根 |
| `SKIN_UNION_HUB_ORIGIN` | 可选 | `https://skin.mualliance.ltd` | hub 站点源（跨域/回调用） |
| `SKIN_UNION_MEMBER_KEY` | 面板真源 | 无 | 成员站凭据（联盟发放，凭据只走 env/面板） |
| `SKIN_UNION_HOST_PUBKEY` | 可选 | `<data>/union-host-pubkey.pem` | 联盟验签用的 hub 公钥文件 |
| `SKIN_UNION_OAUTH2_SIG_KEY` | 可选 | `<data>/union-oauth2-sig.pem` | OAuth2 grant 签名私钥，**需备份** |
| `SKIN_UNION_ALLOW_UPDATEBACKENDKEY` | 面板真源 | `false` | 是否允许 hub 下发更新成员 key |
| `SKIN_UNION_QUERYEMAIL_MODE` | 面板真源 | `full` | 联盟邮箱查询应答：`full` = 返回邮箱、`off` = 403 拒绝；其他值按 `off` 处理（fail-closed） |
| `SKIN_UNION_RESOLVE_NAMES` | 面板真源 | `true` | 是否由本站后台向各成员站的 `/api/yggdrasil` 读取站名（hub 不存站名）。读取只走受控出站（公网地址、禁重定向、固定单一路径、限响应体），且不在请求路径上等待；设为 `false` 后连已读到的名字也不再显示。面板项 `union_resolve_names` 热生效 |

**服务器接入模块**（控制面、可信验证链、可选代理与治理加固已实现，默认关闭；真源在「管理 → 站点设置」）

产品配置、角色、零组件 URL、策略与排错见 [服务器接入手册](server-access.md)。

| 变量 | 必填性 | 默认（源码 / 镜像内） | 说明 |
|---|---|---|---|
| `SKIN_SERVERACCESS_ENABLED` | 面板真源 | `false` | 服务器接入模块开关；启动时仅在面板选项 `serveraccess_enabled` 不存在时使用环境变量兜底，选项存在且合法时优先。读取错误、空值/纯空白或非法值均 fail-closed 关闭，不回退环境变量；合法值为 `1/true/on/yes` 与 `0/false/off/no`（忽略首尾空白、不区分大小写）。面板选项后续热生效。关闭时所有模块 API 统一 404，`/servers` 仍提供 SPA 壳并明确显示模块不可用；开启后提供独立 `/servers` 服主门户、租户/服务器/成员/邀请控制面、按服凭证与白名单/封禁策略、进服事件、平台状态/配额/紧急管理，以及 URL secret / Bearer Header 两种 `hasJoined` 验证入口。进服事件与验证配额持久化；可选 `verify-proxy` 独立子命令、按服 fallback 熔断、按 `EventRetentionDays` 的事件清理、字段白名单导出与宽限期删除均已实现 |
| `SKIN_SERVERACCESS_DELETION_GRACE_HOURS` | 可选 | `168` | 租户删除请求的宽限期小时数，允许 1–8760。请求发生时把截止时间写入 `deletion_due_at`，之后修改配置不会缩短已承诺的期限；平台超管只能在截止时间到达后执行物理删除 |

**服主门户接口**

`/servers` 使用普通网页会话，不接受管理员令牌；租户 owner/admin 可写，viewer 只读。以下端点要求有效的租户成员会话：

- `GET /api/serveraccess/v1/servers?status={status}`、`GET /api/serveraccess/v1/tenants/me/invites`、`GET /api/serveraccess/v1/servers/{id}/whitelist`、`GET /api/serveraccess/v1/servers/{id}/bans`：服主列表按 `id DESC` 分页，`page` 默认 1，`size` 默认 50、最大 200；无法解析或小于 1 的值使用默认值。响应分别保留 `servers`、`invites`、`whitelist`、`bans` 键，并返回 `total`、`page`、`size`。服务器列表额外返回 `quotaUsed`，表示当前租户全部服务器数；`total` 则跟随 `status` 筛选，二者在筛选时可能不同。所有计数均限定当前成员租户，白名单与封禁还限定路径服务器。导出、恢复与验证的非分页路径不受影响。
- `GET /api/serveraccess/v1/servers/{id}/events?before={event_id}&size={1..200}`：按 `id DESC` 游标分页，默认最近 24 小时。`before` 为上一页最后一个事件 id；响应包含 `events`、`nextBefore`、`hasMore`。每条事件只暴露 `id`、`createdAt`、`outcome`、`reasonCode`、`durationMs`、`sourceMode`，不返回玩家身份、IP、邮箱、令牌、全局角色或皮肤。可用 RFC3339 的 `from`/`to` 缩小时间范围，最长为 366 天。
- `GET /api/serveraccess/v1/players/lookup?q={name-or-uuid}`：仅限当前租户 admin/owner；viewer 返回 403。按角色名（不区分大小写）或 32 位 UUID 精确解析，成功只返回 `{uid,name,uuid}`，未找到返回 404。该端点不返回邮箱、IP 或全局资料，服务端门禁不依赖前端是否显示查询表单。
- `GET /api/serveraccess/v1/tenants/me/export`：owner/admin 可下载当前成员租户的 JSON 附件。仅包含租户元数据、服务器与策略、白名单 uid/note/时间、封禁 uid/reason/expiry/时间、owner 可见进服事件，以及凭据 id/mode/status/created/last_used/expires；不包含邮箱、IP、token、secret/hash、全局用户/玩家/纹理或邀请数据。审计只记录租户 id，不记录导出内容。首版按租户批量查询（非空租户固定 6 条数据查询，不随服务器数增长），并执行显式硬上限：1000 个服务器、10000 条白名单、10000 条封禁、100000 条进服事件、10000 条凭据元数据、16 MiB 最终 JSON（含末尾换行）。任一超限返回 `413` 与 `serveraccess.export_too_large`，错误消息注明超限集合及上限；不静默截断、不返回附件、不写导出审计。内部配置只能降低上限，不能抬高这些硬上限。
- `POST /api/serveraccess/v1/tenants/me/delete-request`：仅 owner。要求 `application/json` 请求体 `{"confirmation":"<精确租户名>"}`。服务端在锁定生命周期行后直接比较，不 trim、不忽略大小写；缺失、部分名称或首尾空格返回 400 且不写状态。精确匹配时原子把租户置为 `deleting`、暂停全部服务器、吊销全部凭据并固定删除截止时间；默认宽限期 7 天。重放仍要求精确确认并返回原截止时间。viewer/admin 返回 403。
- `POST /api/admin/v1/serveraccess/tenants/{id}/delete`：仅 permission=2 网页超管会话。要求 `application/json` 请求体 `{"confirmation":"<精确租户名>"}`，按同一锁定行精确比较；确认错误（含 `{}`）返回 400，不删除任何 `sa_*` 数据、不写删除审计。租户未请求删除或截止时间未到时返回 409；到期后在事务内执行既有 `sa_*` 级联删除，重复删除返回 404。全局用户、玩家和纹理始终保留。

服务器 id 始终从当前成员租户解析；跨租户服务器返回 404。模块关闭时上述 API 均返回 404；`/servers` 不受模块门禁拦截，仍返回 SPA 壳并显示明确的不可用状态。未知 `/servers/` 子路径仍为 404，不退化成 SPA 页面。

平台创建租户时，租户、首位 owner 成员关系与 `serveraccess_tenant_create` 审计在同一事务中提交。服主 `PATCH /api/serveraccess/v1/servers/{id}` 的稀疏服务器字段、owner 策略字段与 `serveraccess_server_update` 审计也在同一事务中提交；store 按 tenant → server → policy 加锁，拒绝 deleting 租户更新，并防止 owner 状态更新覆盖平台停服。审计表写入失败时返回 5xx，相关业务写入全部回滚；排错时不要通过关闭审计或忽略审计错误来恢复写入。此修复不新增环境变量、表或列，也不需要数据迁移。

**管理浏览器会话、机器令牌与 Origin 门禁**

- 浏览器管理面板与 `/servers` 只发送同源 `skin_session` Cookie，不读取、保存或发送 `admin_token` / `X-Admin-Token`。普通管理 API 的无 Cookie `X-Admin-Token` 机器通道仍保留；带非空会话 Cookie 时只按会话判定，坏会话不会回退到机器令牌。Server Access 平台接口只接受网页超管会话。
- Cookie 会话写请求共用 `origingate.SameOrigin`：非空且非 `null` 的 `Origin` 必须可解析且 `Host` 与请求 `Host` 不区分大小写地一致；否则 `Sec-Fetch-Site` 必须是 `same-origin` 或 `none`。缺失、畸形或跨源证据返回 403 `admin.origin_mismatch`，安全方法不要求证据。
- Web API Cookie 写请求、管理 API 会话写请求、Server Access 控制面写请求和 OIDC Device API 会话 POST 都受该门禁保护。无 Cookie 公开请求、无 Cookie 机器令牌请求、按服 URL secret/Bearer 验证，以及 OIDC `/oauth/token`、`/device_authorization`、`/authorize`、`/revoke` 协议端点不套用此门禁。

**服务器接入验证与凭证运维**

当前实现提供两个标准 `hasJoined` 入口，成功返回本地签名 profile 或官方原样响应，拒绝/未命中/故障返回空 204：

- URL secret：`GET /v/<secret>/sessionserver/session/minecraft/hasJoined`，secret 只放在独立路径段。
- Bearer Header：`GET /api/serveraccess/v1/servers/<public_id>/hasJoined`，请求头为 `Authorization: Bearer <secret>`。

凭证只展示一次，数据库只存 SHA-256 摘要。白名单按本地账号 `uid` 执行；`whitelist_enabled=true` 时完全禁用官方 fallback，已知玩家没有本地 join session 与未知玩家一样拒绝，不按昵称认领官方身份。未开启白名单时，官方 fallback 只在真实本地 miss、按服开关与平台全局开关均开启、且既有 Yggdrasil fallback 开关也开启时回源；官方 identity 用于事件，但未显式绑定时事件 `uid` 必须为空。

**fallback 熔断、事件保留与紧急治理**

- 每个服务器进程独立维护按服熔断：连续 5 次官方上游故障打开 30 秒；半开只放行 1 次探测，健康响应（包括正常 204）关闭熔断。上游 4xx/204 不计为基础设施故障。`MaxConcurrent` 同时约束本地验证与官方 fallback，并按服务器隔离。
- 熔断只拦官方 fallback，不拦本地 session、白名单、平台/本服封禁、租户停用、服务器停用或凭证吊销；这些判定每次请求都读实时状态。proxy 只是无缓存转发，因此紧急控制同样立即生效。
- 模块开启时启动一个事件保留 worker，启动时立即清理一次，此后每小时一次；按每服 `EventRetentionDays` 计算 UTC 截止时间并每批删除 1000 条，严格早于截止时间的事件才删除。模块关闭、面板热关或进程退出会停止 worker；单服失败记指标并继续其他服务器。多实例同时清理是幂等的，但没有分布式 leader。
- 熔断与并发计数是进程内状态，多副本部署时每个副本独立执行；需要全局限流时应只在网关/单副本层部署验证面。

**可选 `skin-nexus verify-proxy`（S3/S4 不依赖）**

proxy 不读 `SKIN_*` 主站配置、不连接数据库，只接收 public server id、upstream API root 和 Header 模式 credential。它暴露：

- `GET /sessionserver/session/minecraft/hasJoined` 与 `GET /api/yggdrasil/sessionserver/session/minecraft/hasJoined`：本地标准入口；
- `GET /healthz`：进程健康；
- `GET /metrics`：proxy 指标，默认只监听 `127.0.0.1:25565`，不要暴露到公网。

请求只转发 `username`、`serverId`、`ip`，去掉客户端 Authorization/Cookie 并注入配置的 Bearer credential。成功 profile 原样返回；上游 204、4xx、认证失败、重定向与最终 5xx/网络/超时均保持标准空 204。仅网络瞬断、超时和 5xx 重试，默认最多重试 2 次（总计 3 次），204/4xx 不重试。TLS 默认校验系统根证书，可指定私有 CA；没有跳过校验开关。响应统一带 `Cache-Control: no-store`、`Referrer-Policy: no-referrer`。

| 环境变量 | flag | 默认 | 说明 |
|---|---|---|---|
| `SKINNEXUS_VERIFY_PROXY_PUBLIC_ID` | `--public-id` | 无 | 必填，`srv_` 开头的 public server id |
| `SKINNEXUS_VERIFY_PROXY_UPSTREAM` | `--upstream` | 无 | 必填，HTTP(S) API root；禁止 query、fragment、userinfo |
| `SKINNEXUS_VERIFY_PROXY_CREDENTIAL` | 无 | 无 | Header 模式 secret；与 credential-file 二选一，不提供命令行 flag |
| `SKINNEXUS_VERIFY_PROXY_CREDENTIAL_FILE` | `--credential-file` | 无 | secret 文件；Unix 权限必须为 owner-only，Windows 需自行限制 ACL |
| `SKINNEXUS_VERIFY_PROXY_CA_FILE` | `--ca-file` | 无 | 可选私有上游 CA PEM |
| `SKINNEXUS_VERIFY_PROXY_LISTEN` | `--listen` | `127.0.0.1:25565` | 本地监听地址 |
| `SKINNEXUS_VERIFY_PROXY_READ_TIMEOUT` | `--read-timeout` | `5s` | 本地读超时 |
| `SKINNEXUS_VERIFY_PROXY_WRITE_TIMEOUT` | `--write-timeout` | `15s` | 本地写超时，覆盖默认 3 次上游尝试与退避 |
| `SKINNEXUS_VERIFY_PROXY_HEADER_TIMEOUT` | `--header-timeout` | `5s` | 本地请求头读取超时 |
| `SKINNEXUS_VERIFY_PROXY_REQUEST_TIMEOUT` | `--request-timeout` | `4s` | 每次上游尝试总超时 |
| `SKINNEXUS_VERIFY_PROXY_MAX_BODY_BYTES` | `--max-body-bytes` | `65536` | 本地请求体上限；hasJoined 本体必须为空 |
| `SKINNEXUS_VERIFY_PROXY_MAX_HEADER_BYTES` | `--max-header-bytes` | `16384` | 本地请求头上限 |
| `SKINNEXUS_VERIFY_PROXY_RETRIES` | `--retries` | `2` | 瞬断重试次数，范围 0..5 |
| `SKINNEXUS_VERIFY_PROXY_RETRY_BACKOFF` | `--retry-backoff` | `100ms` | 首次重试等待，指数退避且单次封顶 2s |

推荐把 header secret 写入仅服务账号可读的文件，而不是放进命令行或 unit 的 `Environment=`：

```bash
install -m 600 /dev/null /etc/skin-nexus/verify-proxy.credential
# 用安全编辑器把控制面创建的 Header secret 写入该文件，不加引号或额外空格
/opt/skin-nexus/skin-nexus verify-proxy \
  --public-id srv_你的公网id \
  --upstream https://skin.example.com \
  --credential-file /etc/skin-nexus/verify-proxy.credential
```

配置缺失、secret 无效、文件权限过宽、TLS 证书不受信或 listener 失败都会拒绝启动/请求；非法配置的错误文本不回显 secret。日志只写固定标签（`verify_proxy listening`、`verify_proxy upstream_failure`、固定 reason），不写 secret、URL、query、body、玩家身份或客户端头。轮换后必须重启 proxy 进程加载新文件；吊销和停服不需要重启。

**监控与告警**

主站 `SKIN_METRICS=1` 的 `/metrics` 与 proxy 本地 `/metrics` 默认关闭/仅环回监听，采集端需先做网络访问控制。应用直接导出的服务器接入指标如下：

| 指标 | 标签 | 含义 |
|---|---|---|
| `http_requests_total` | `method`、`status` | 全站 HTTP 请求数；可观察 204/5xx，但没有路由标签，不能单独筛出验证请求 |
| `serveraccess_event_write_failures_total` | 无 | 进服事件持久化失败；验证结果不变，但事件/配额派生监控会漏计 |
| `serveraccess_fallback_breaker_open_total` | 无 | 按服官方 fallback 熔断打开次数 |
| `serveraccess_retention_cleanup_failures_total` | 无 | 保留策略读取或单服事件清理失败 |
| `verify_proxy_upstream_failures_total` | `reason` | proxy 最终上游失败；reason 仅为 `network`、`timeout`、`upstream_status`、`response_too_large`、`canceled`、`invalid_request` |

应用没有直接导出按验证路由的延迟直方图或配额拒绝计数器。部署采集器时，把 URL secret 与 Header 两种验证路由归一为固定 `route="serveraccess.verify"`，不得使用原始 URI；`source_mode` 只能取 `url_secret` 或 `header`。采集器侧使用以下固定名称（不是应用内置指标）：

- `serveraccess_verify_requests_total{route,status,source_mode}`：验证请求数，status 使用实际 HTTP 状态；204 是正常的拒绝/未命中，不能当作 5xx。
- `serveraccess_verify_duration_seconds{route,source_mode}`：验证延迟直方图，必须含 `le` 桶。
- `serveraccess_quota_denials_total{route,source_mode}`：从 `sa_join_events.reason_code` 的 `quota_exceeded` 与 `concurrent_limit` 聚合。事件写入失败会漏计，因此必须与 `serveraccess_event_write_failures_total` 同时告警。

安全标签白名单只有 `route`、`status`、`source_mode`、固定 `reason` 与直方图 `le`。禁止添加 secret、原始 path/query、Authorization、body、玩家名/UUID/uid、邮箱、IP、tenant_id、server_id、credential_id、request_id；告警正文与工单也不得回显这些值。

Prometheus 告警示例（阈值需按实际流量调整；查询与通知均不带凭据或路径）：

```yaml
- alert: ServerAccessVerify5xx
  expr: sum(rate(serveraccess_verify_requests_total{route="serveraccess.verify",status=~"5.."}[5m])) > 0.05
  for: 5m
  labels: { severity: page }
  annotations: { summary: "Server-access verification is returning 5xx" }
- alert: ServerAccessVerifyLatency
  expr: histogram_quantile(0.95, sum by (le, route, source_mode) (rate(serveraccess_verify_duration_seconds_bucket{route="serveraccess.verify"}[5m]))) > 1
  for: 10m
  labels: { severity: ticket }
  annotations: { summary: "Server-access verification p95 exceeds one second" }
- alert: ServerAccessQuotaDenials
  expr: sum(rate(serveraccess_quota_denials_total{route="serveraccess.verify"}[5m])) / clamp_min(sum(rate(serveraccess_verify_requests_total{route="serveraccess.verify"}[5m])), 0.001) > 0.2
  for: 10m
  labels: { severity: ticket }
  annotations: { summary: "Server-access quota denials exceed one fifth of requests" }
- alert: ServerAccessEventWriteFailures
  expr: increase(serveraccess_event_write_failures_total[5m]) > 0
  for: 1m
  labels: { severity: page }
  annotations: { summary: "Server-access join events are not being persisted" }
- alert: ServerAccessFallbackBreaker
  expr: increase(serveraccess_fallback_breaker_open_total[10m]) > 0
  for: 1m
  labels: { severity: ticket }
  annotations: { summary: "Server-access official fallback circuit opened" }
- alert: ServerAccessRetentionFailures
  expr: increase(serveraccess_retention_cleanup_failures_total[15m]) > 0
  for: 5m
  labels: { severity: ticket }
  annotations: { summary: "Server-access event retention cleanup is failing" }
- alert: VerifyProxyUpstreamFailures
  expr: sum(rate(verify_proxy_upstream_failures_total{reason=~"network|timeout|upstream_status|response_too_large"}[5m])) > 0.1
  for: 5m
  labels: { severity: ticket }
  annotations: { summary: "Optional verify proxy upstream failures are sustained" }
```

204/5xx 的比例与延迟观察依赖上述采集器归一化；只开应用 `/metrics` 时只能看到全站状态计数。出现熔断打开/retention 失败时应用同时写固定标签 `serveraccess.fallback breaker_open` 或 `serveraccess.retention cleanup_failed`；proxy 上游失败写 `verify_proxy upstream_failure`。结构化日志不得附带原始验证 URL。

**`/v/` 路径本身就是凭据，运维边界比普通页面更严格：**

| 层 | 当前部署必须满足 |
|---|---|
| 应用 | 验证响应带 `Cache-Control: no-store`、`Referrer-Policy: no-referrer`；应用日志只写固定路由标签，不记录原始 path/query、Authorization 或 body |
| Nginx / 宝塔反代 | 对 `/v/` 关闭缓存（`proxy_cache off`）与访问日志（`access_log off`）；若必须留访问日志，只记状态、耗时、字节数，不启用带 `$request`/`$uri`/`$args` 的格式。禁止 rewrite、`return` 或错误页重定向到带原 URL 的 `Location` |
| WAF / 入侵检测 | 禁止采集完整请求 URL/path/query、Authorization 与 body；拦截页、告警通知和工单导出不得回显 secret path |
| CDN / 网关 | `/v/` 全部绕过缓存，不记录完整 URL，不做跨域/规范化重定向；边缘错误页不得回显原路径 |
| APM / tracing | 将路由归一为固定标签 `serveraccess.verify`；关闭 raw URL/path/query/header/body 采集，secret 不得进入 span 名称、tag、异常文本或指标标签 |

对外只允许 TLS（HTTPS）；不要给 secret 加 query 参数，也不要把带 secret 的 URL 放进 Referer、页面链接、工单、聊天记录或监控截图。反代不要覆盖应用已下发的 `Cache-Control` 与 `Referrer-Policy`。MC/authlib 调试日志、端侧配置和抓包仍可能暴露 URL，因此泄漏后按下面的流程立即吊销，不能只靠删除某一层日志。

**凭证轮换与紧急吊销：**

1. 在模块控制面为对应服务器创建 `url_secret` 或 `header` 凭证，或对现有凭证调用 `POST /api/serveraccess/v1/servers/{id}/credentials/{cid}/rotate`（JSON body 为 `{"mode":"url_secret"}` 或 `{"mode":"header"}`）。响应中的明文 secret 只出现一次。
2. 把新 API root 配置到 authlib-injector，或把新 secret 配置到验证代理的 Bearer Header；先用新配置验证进服，再处理旧配置。轮换默认保留 24 小时重叠窗口。
3. 新配置确认可用后，调用 `POST /api/serveraccess/v1/servers/{id}/credentials/{cid}/revoke` 吊销旧凭证；重叠期结束旧凭证也会自动失效。
4. 若 secret 已泄漏，跳过重叠等待，立即吊销旧凭证并换新；同时检查各层日志/追踪/缓存并按事件处置流程清理已采集的副本。URL secret 与 Header secret 都按同一凭据纪律处理。

**联盟入站的部署约束**

hub 会主动回调本站 `api/union/member/*`，每次请求带三头签名，验签窗口是
`[-10s, +30s]`，重放防护靠 nonce 缓存。两件事因此成为硬约束：

1. **同一进程内去重，跨进程不去重**。nonce 缓存是进程内存，不落库；进程内由一个 30s
   周期的清理协程回收过期 nonce（启动时拉起、停机时随上下文退出），安静站点不会把过期
   nonce 攒在内存里。多副本（或多台机器共享一个库）部署时，同一个合法签名会在每个副本
   各放行一次——窗口只有 40 秒，危害有限但不是零。**要么保持联盟入站单副本，要么把这条
   当作已知接受度**。老插件用 Laravel cache（Redis/memcached）跨进程共享，所以那边没有
   这个问题。
2. **服务器时钟要同步**。偏移超过上面那个窗口，hub 发来的签名会被本站当成过期或
   未来而拒收，症状是「联盟页面看着正常，但 hub 侧的列表/密钥/改名更新静默不生效」。
   管理 → 联盟 → 自助诊断里「与 Union 的时钟差」一行用的就是这同一组阈值，
   超出会显示「注意」并写清后果；它读的是 hub 响应的 `Date` 头，秒级精度足够。

另外：`union_api_root` 决定本站出站目标，只有管理员可改，改错成内网地址不会有额外
拦截（hub 那条出站走的是普通 HTTP 客户端，与插件/主题市场的受控出站不是同一条路）。
成员钥匙会随请求头发出，所以这一项按凭据对待。

**数据路径与密钥**（`<data>` = `SKIN_DATA_DIR`；镜像内 `/data`，源码默认 `./data`）

| 变量 | 必填性 | 默认（源码 / 镜像内） | 说明 |
|---|---|---|---|
| `SKIN_DATA_DIR` | 可选 | `./data` / `/data` | 统一数据根，textures/、themes/、各类密钥都在它下面 |
| `SKIN_TEXTURES_DIR` | 可选 | `<data>/textures` | 材质存储目录 |
| `SKIN_THEMES_DIR` | 可选 | `<data>/themes` | 主题包目录（市场安装与本地上传都落这里） |
| `SKIN_PLUGINS_DIR` | 可选 | `<data>/plugins` | 插件包目录 |
| `SKIN_SIGN_KEY` | 可选 | `<data>/sign-key.pem` | Yggdrasil 纹理签名私钥，**丢失 = 全网皮肤失效，务必纳入定期备份** |
| `SKIN_PLUGIN_STATE_DIR` | 可选 | `<data>/plugins/.state` | 安装与回滚记录、目录摘要、未完成的切换日志，**需与插件目录和数据库一起备份** |
| `SKIN_PLUGIN_SECRET_KEY` | 可选 | 无 → 自动生成 `<data>/plugin-secrets.key` 与 `<data>/account-secrets.key` | 插件配置与账号两步验证（TOTP）密钥的加密主密钥（AES-256-GCM），**需一并备份** |
| `SKIN_LEGACY_ENV` | 可选 | 无 | **从老站迁移且用户密码非 bcrypt/argon2 PHC 格式时必设**：指向挂载进容器的老站 `.env`（盐链来源），否则这些存量用户无法登录（见 [migration.md](migration.md)） |

**建表与迁移**

| 变量 | 必填性 | 默认（源码 / 镜像内） | 说明 |
|---|---|---|---|
| `SKIN_AUTO_MIGRATE` | 可选 | `false` / `true` | 追踪式建表/补表：`schema_migrations` 逐文件记标，空库全量、既有库自动补新文件（树里最新一号见 `migrations/<引擎>/`，三套引擎同号对齐） |
| `SKIN_MIGRATIONS_DIR` | 可选 | `./migrations` / `/app/migrations` | 迁移树根目录，启动时按连接引擎取 `<目录>/<mysql\|sqlite\|postgres>/` |

**插件市场与主题市场**（语义一致：默认值编译内置，零配置即可用）

| 变量 | 必填性 | 默认 | 说明 |
|---|---|---|---|
| `SKIN_PLUGIN_MARKET_URL` | 可选 | 官方 `…/skin-nexus-plugins/v1/registry.json` | 签名 registry；**显式置空 = 关闭插件市场**；下游 fork 改成自己的 registry |
| `SKIN_PLUGIN_TRUST_KEYS` | 可选 | 官方公钥（编译内置，`market-2026-10:<pub>`） | `keyId:base64pub,...`；**显式置空 = 拒绝一切市场/签名安装**；换源时填自己的公钥 |
| `SKIN_PLUGIN_UPLOAD_MAX` | 可选 | `67108864`（64 MiB） | 插件包上传上限（也是 multipart 的 body 预算） |
| `SKIN_THEME_MARKET_URL` | 可选 | 官方 `…/skin-nexus-plugins/themes/v1/registry.json` | 主题签名 registry；**显式置空 = 关闭主题市场浏览** |
| `SKIN_THEME_TRUST_KEYS` | 可选 | 官方公钥（编译内置，`theme-market-2026-11:<pub>`） | 与插件市场**独立密钥**；**显式置空 = 市场安装关闭**，后台本地上传仍可用。官方公钥另见分发仓库 `v1/keys.json` |

> - 「未设置」与「设为空串」在两个市场 URL/TRUST_KEYS 上是**不同**语义（`os.LookupEnv`）：未设置 → 官方默认；空串 → 关闭。
>   其余布尔/路径类变量走 `getenv`，空串等同于未设置。
> - 主题包上传上限固定 16 MiB（`internal/thememkt`），无对应 env。
> - 市场安装只认签名与摘要，不认 CI 状态；registry 有 90 天有效期，到期续签由分发仓库 CI 每周自动完成
>   （剩余 <60 天即重签推送），站长无需动手；细节见 [plugin-publishing.md](plugin-publishing.md) §7。

**签名 ZIP 资源上限**

托管安装的插件在启动和回滚时校验目录摘要。旧版托管安装缺少摘要记录，或目录与记录不一致时，插件会停止加载，也不能回滚到该副本。请从可信来源重新安装原包，保留数据库中的配置。遇到超大文件或非常规文件时，使用签名验证通过的包重装，宿主会将损坏的目录整体隔离。手动放置且从未托管的开发目录不受影响。

新回滚回执只保存上一版的公开配置，回滚沿用密库中的当前值。旧顶层密钥按原名精确读取，重新写入时自动换用编码键。配置保存报错时先核对数据库连接和插件发现状态，确认 `plugin_meta` 已有该插件行。提交回执可能丢失，先重新读取配置再决定是否重试轮换。

**修正旧版密钥声明**

1. 配套备份数据库、插件目录、状态目录和密钥箱密钥。修正版只在字符串属性上声明密钥，移除数组及元素的敏感注解，消除同组密钥名的大小写冲突和顶层 `~nested:` 前缀，把组默认值拆到公开字段。若歧义字段无密文、无实值，可直接托管安装或手动替换后重载。宿主会清理相关空值，包括普通嵌套密钥删除后遗留的无用空父对象，保留其他设置。
2. 若提示旧敏感值存在歧义，停用插件并停止所有写入该库的实例。按原始大小写、对象层级和版本核对 `plugin_meta.manifest`、`plugin_meta.config` 及 `plugin_secrets`。先在凭据提供方撤销并轮换相关凭据，安全保存恢复资料。历史数据库已经覆盖的值无法从现有行中还原。
3. 在一个事务中锁定该插件的元数据和密钥行（MySQL、PostgreSQL 用 `SELECT … FOR UPDATE`，SQLite 用 `BEGIN IMMEDIATE`）。仅移除配置 JSON 中受影响的属性，包括整条敏感数组、冲突的各个键、旧保留名或标为密钥的非字符串属性。保留无关字段和历史清单。缺失、`null`、空字符串、空数组和空对象可视为已清空，数字 0 和布尔 false 仍是实值。
4. 逐行核实归属，只删除上述字段对应的密文行。按字节精确匹配插件名和键（MySQL 用 `BINARY`），核对原顶层键及编码键。常规顶层编码是 `~nested:top:` 加原名 UTF-8 字节的 SHA-256 小写十六进制。旧版字面 `~nested:` 键需检查原键。嵌套编码是 `~nested:` 加完整路径字符串数组经 Go `json.Marshal` 编码后的 SHA-256 小写十六进制，例如路径数组 `["group","key"]`，点号不分层。遇到同名归属不清、摘要碰撞或备份不全立即回滚。复核其余配置和密文未变再提交，启动后安装修正包，填入新凭据，启用并验证。
5. 非空配置缺少匹配的 SQL 清单时，同名同版本的磁盘文件不能证明旧值可公开。仅在有密钥箱且所有存量字段均能按密钥加密保留时，可用磁盘声明辅助导入。其余情况停服后从对应版本的配套备份恢复 `plugin_meta.manifest` 和原密钥箱，再重载。不要清空配置或删除切换日志。保存回执丢失后，重载、启用和替换也要先在新事务内锁行重读，核对失败时保持锁定。

**手动升级后的配置修复**　启动时若新清单缺少必填值，后台修复表单会保留仍然有效的公开字段并掩盖密钥。补齐后保存，再重载插件或重启。保存会同时提交配置、密钥改动及配置声明，原有包身份和守卫范围继续有效，直到新包成功加载。若文件已变化，宿主会重新校验实际目录、清单和配置。仍有错误时请核对版本并恢复匹配的包。

**更换宿主**　先停止旧宿主接收插件变更，再启动新宿主。启动对账覆盖旧宿主已经发起但尚未确认的提交，不提供多个宿主同时管理同一插件目录时的写入协调。

**启动与守卫恢复**　更换进程或连接池后，宿主先核对未决激活，再读取启用清单。读取配置和旧密钥前会等待元数据写入完成。任务队列的租约恢复不能替代这两步。发现未完成、启用列表无法读取或启用中的插件激活结果未明时，除已显式开启的紧急旁路外，全部已知守卫操作都会被拒绝。数据库重新连通或锁等待超时解除后还需重新发现并完成对账，可重启服务。普通实例故障沿用已提交的拒绝范围，无法确定时保守拒绝。托管切换失败后，宿主只恢复与 SQL 已提交版本、内容摘要、启用状态及拒绝范围一致的旧包。清单中的 JSON 数字按精确数值核对。若手动目录已被替换或无法核实，实例保持错误态。请恢复匹配的已提交原包或安装经审核的修正版。

托管切换先同步候选文件和切换日志，再改名、同步相关目录并提交数据库。新回滚副本及回执通过核验后才清理上一份副本。目录同步取决于文件系统支持，Windows 等环境在断电后仍可能丢失目录项。请将数据库、插件目录（含 `.state`）和加密所用密钥配套备份。

数据版本已升级时，停用插件也无法回滚到需要更低数据版本的包。切换以数据库提交为准。提交后若目录记录重试写入仍失败，已发布的版本继续服务，健康状态显示为 `degraded`。修复状态目录的写权限或可用空间后，重载插件或重启即可重试收尾。无法判定提交结果时保留切换日志，单个插件恢复失败不影响其他插件加载。

只有孤立日志、没有现役目录或启用记录的名称不占 64 个安装名额。恢复失败会记录告警，同名安装、回滚和卸载仍要核对待处理日志。清理前停服并备份，逐名核对启用项、安装事务、元数据、现役与暂存和回滚目录。仅将确认没有对应事务或数据的畸形孤立日志移至状态目录外隔离，重启复核。无法确认时保留现场。

**SQL 已提交但现役目录丢失时**，若状态目录中仍有 `pending/<name>.json` 且插件恢复失败，普通覆盖安装会被拒绝。请停服，保留数据库和整个插件状态目录。将日志的 `ID` 与 `plugin_install_tx` 中状态为 `loaded` 或 `disabled` 的记录核对，并核对 `Incoming` 与 `plugin_meta` 中的版本和包摘要。从对应备份还原完整的 `<plugins>/<name>/`，或从可信来源取得 SHA-256 与 `Incoming.Checksum` 一致的原包，将其中包含 `plugin.json` 的目录原样还原（含包内的 `bundle.json`）。重启后宿主复核 `Incoming.TreeSHA`，成功后补齐回执、移除待处理日志。请确认插件状态和版本。无法取得匹配内容时保持该插件停用，切勿删除日志、修改摘要或用旧回滚目录顶替现役目录。

签名包在摘要与解压时都执行有界读取：最多 4096 个条目，单条目名称不超过 512 字节且必须是安全相对路径，单个非目录条目不超过 32 MiB，全部条目解压总量不超过 64 MiB，压缩比不超过 200；`bundle.json` 元数据读取上限为 1 MiB。摘要路径按实际解压字节复核单条目与总量，解压路径校验声明总量并限制每次实际读取；超限即拒绝，不会静默截断。市场下载的单个 ZIP 制品上限 32 MiB，与解压后的 64 MiB 总量是两个不同预算。完整格式见 [plugin-spec.md](plugin-spec.md) 与 [plugin-publishing.md](plugin-publishing.md)。

**compose 文件专用**（不是进程变量，由 `docker-compose*.yml` 展开）

| 变量 | 必填性 | 默认 | 说明 |
|---|---|---|---|
| `SKIN_IMAGE_TAG` | 可选 | `latest` | 镜像标签；固定版本用 `sha-<commit>`，回滚 = 改回旧 sha 再 `up -d` |
| `SKIN_PORT` | 可选 | `8080` | 宿主机发布端口（quickstart 文件用） |
| `SKIN_DB_PASSWORD` | 必填 | 必填（`:?` 守卫） | 内置库业务账号口令 |
| `SKIN_DB_ROOT_PASSWORD` | 必填 | 必填（`:?` 守卫） | 内置库 root 口令 |

集成测试专用的 `SKIN_TEST_DSN` 见 [build.md](build.md)，不属部署面。

**env 与管理面板的优先级（分键，别想当然）**

站点类设置大多已迁「管理 → 站点设置」（站点名 / 皮肤域 / 邀请码 / 验证门 / mail 五键 / ygg 六键 /
Union 八键），但生效优先级按键区分：

| 项 | 谁赢 | 备注 |
|---|---|---|
| `site_url` | 面板 option | 影响页面链接、sitemap、**纹理/预览/头像 URL**（含 ygg 签名里的那串），重启后一起变；OIDC issuer 仍只认 `SKIN_OIDC_ISSUER`/`SKIN_BASE_URL` |
| `site_name` / `server_name` / `skin_domains` | **显式 env** | 想在面板改这三项就别在 compose 里设对应 env（compose 默认已不设） |
| `union_enabled` / `union_api_root` / `union_member_key` | 面板，且热切换立即生效 | 其余站点设置重启生效 |
| DSN、`SKIN_ADMIN_TOKEN`、插件密钥加密键 | 只走 env | 面板不落库；SMTP 口令在面板可写但**只写不读**（见下） |

散点变量说明：`SKIN_ADMIN_TOKEN`、`SKIN_MOJANG_FALLBACK`、`SKIN_LEGACY_ENV`、
`SKIN_PLUGIN_SECRET_KEY` **不在 `config.go`**（分别在 `adminapi`、`main.go` 里直接 `os.Getenv`；
`SKIN_SMTP_*` 则在 `config.go` 读入）——
`config.go` 是主入口但不是唯一清单，完整真源以本节表为准（与代码逐条对齐；集合由 `check-docs` 双向比对，
所以这里不写「共几个」这种一改就漂的数字）。

### 2.4 启动与验收

```bash
docker compose up -d
docker compose ps            # 等两个服务 healthy（镜像内置 HEALTHCHECK 探 /healthz，DB 探活）
curl -s http://127.0.0.1:8080/api/yggdrasil | head -c 300    # 元数据 JSON（用不带斜杠的规范地址，和启动器里填的那串一致）
# 浏览器打开 /setup（或任一 SPA 路由）→ 空库自动进安装向导
```

首启链路（空库）：自动迁移建表（`SKIN_AUTO_MIGRATE=true`）→ 访问 `/setup`（或任一 SPA 路由）自动进入向导
（建管理员/站点名/皮肤域）→ **向导是一次性门**：完成后永久 404，向导里建的账号即**超级管理员**（`permission=2`）。
若目标库已有用户（如迁移导入后），向导自动跳过（users>0 即视为已初始化）；此时管理员
需在导入前用向导创建，或导入后用 SQL/管理接口补建——顺序详见 [migration.md](migration.md)。
旧版本建的站点若只有 `permission=1` 管理员、没有任何超管，启动时会幂等提升最老的管理员为超管并记录 uid。

> 向导最后一步会把你填的**站点地址**与环境变量 `SKIN_BASE_URL` 摆在一起，不一致时会明确警告。
> 该地址写进面板 `site_url`（管理 → 设置 → 站点地址），优先级高于 env：用局域网 IP 或
> `http://localhost:8080` 完成向导，站点就会用它拼所有材质链接——客户端多半取不到图，
> 表现是「皮肤站正常、进服没皮肤」。当场改最省事，事后在面板里改完**重启容器**即可。

> 端口收敛建议：8080 只对反代放开（ports 写 `127.0.0.1:8080:8080` 或防火墙收敛）——
> 同宿主/同网桥的其它容器处于 XFF 信任区，可伪造最后一跳绕过限流。

### 2.5 升级

服务收到停机信号后，HTTP 排空最多使用总体 9 秒宽限期中的 8 秒。宿主等待已接纳的钩子、在途任务和业务协程收尾，再停止接纳 Union 出站任务并排空队列，最后释放数据库。Union 使用 8 个工作协程和 128 个缓冲名额。单进程内，同一 UUID 已接纳的建角、改名、退役按提交顺序逐个完成请求，销号整批占一个名额。投递为尽力而为，队列满、网络故障或宽限期耗尽都可能导致失败。进程会等待资源清理完成，请为容器退出留出余量。

```bash
docker compose pull && docker compose up -d    # 只换容器，卷不动，数据零丢失
# 新版会自动补齐新 DDL（追踪式迁移）；回滚 = image 改回旧 :sha-* 再执行同命令
```

> **回滚只换代码、不回滚 schema**：迁移引擎只进不退，新 DDL 已落库且旧镜像会继续用它
> （加列无感，但删列/改语义的迁移会让旧代码出错）——破坏性变更前先做 §2.6 备份。

> **升到「手臂模型按像素判定」的版本后补做一次存量校正**（0.5.x 起）：旧数据里的 `model`
> 来自上传者当时的声明，可能与像素不符。先用同一套 `SKIN_*` 环境变量试运行看差异条数，
> 确认后再写库——校正会同时改变游戏内手臂宽度、`/avatar`、`/preview` 与皮肤库 steve/alex
> 筛选的结果，玩家可感知，所以默认不自动执行：
>
> ```bash
> docker compose run --rm skin-nexus redetect-models            # 只报告，不写库
> docker compose run --rm skin-nexus redetect-models --apply    # 按报告结果写库
> ```
>
> 命令幂等，可反复执行；大库可先 `--limit 500` 试一段。文件缺失或不可解码的材质只计数、不猜测。

<details>
<summary><b>升到「令牌只存摘要」的版本：这次升级不可回滚（升过 0.6.x 前必读）</b></summary>

> **升到「会话与启动器令牌只存摘要」的版本：这一次升级不可回滚**。新版首次启动会在一个事务里把
> `web_sessions.token`、`ygg_tokens.access_token`、`ygg_join_sessions.access_token`、
> `oidc_refresh_tokens.token` 四处凭证列改写为 `hex(sha256(原值))`，并在同一事务里落一枚
> `options` 标记；启动日志给出改写行数（`auth: rewrote N stored token(s) as digests (this happens once)`），
> 只跑一次。摘要不可逆：代码退回旧版后，库里已经取不出原文，比对一律落空，**所有网页会话与启动器登录都要
> 重新登录一次**（账号密码不受影响），且无法用代码修复。要退回只有两条路——接受重登，或按 §2.6 从升级前的
> 备份恢复。所以 `pull` 之前先备份。
>
> `oidc_refresh_tokens.token` 在这一列里最要单独说一句：它是 OIDC 设备码登录发给启动器的**刷新令牌**，
> 30 天有效、按主键原文精确比对，拿到它就能换出新的 access+refresh 对——比 E1 当初收的那三列更长命。
>
> 客户端手里那把原文不受影响：比对与查库都走同一套摘要，升级瞬间仍在线的会话继续可用（含 `validate` /
> `refresh` / `join` / `hasJoined`）。`ygg_tokens.client_token` 故意保持原文——它单独不能认证任何事
> （用到它的端点都还要求一把有效 accessToken），而 Yggdrasil 要求服务端把它原样回吐，摘要形式做不到。
> OIDC 的 `code` / `device_code` 也是原文：一次一用、几分钟就失效；`user_code` 更是故意留原文，
> 它只有 8 位、给人抄录，摘要形式反而把「读到库」变成「离线爆破」。
> 升级后可核对：`fsck` 会输出 `credentials_at_rest rows=N digest_migrated=true`。
>
> 「读到库不等于读到还能用的登录态」这句在**诊断模式开着时**有一个例外：明细行会按窗口内的原样存下
> 令牌。它按固定的 24 小时单独抹掉、与上面这四处摘要无关，细节见 §2.7。

</details>

> **材质目录对账 `fsck`**（缺省只读）：报「有文件无行」的孤儿字节、「有行无文件」的悬空引用、
> 只被墓碑引用的违规文件，以及 `AUTOINCREMENT` 之前留下的行 id 错配格。`--fix` 只 unlink
> **既无行也无墓碑**的地址——被墓碑引用的是违规判定的最后一份物证，不自动删；`--deep`
> 再把每个文件重哈希与文件名比对：
>
> ```bash
> docker compose run --rm skin-nexus fsck          # 只报告
> docker compose run --rm skin-nexus fsck --fix    # 只清无引用的孤儿文件
> docker compose run --rm skin-nexus fsck --deep   # 连内容是否与文件名相符一起验
> ```
>
> ⚠️ SQLite 没有跨进程 advisory lock，跑 `--fix` 前先停服：命令内部会「在锁内重读一次确认仍无
> 行引用」，而并发上传进程看不见这把锁（MySQL / PostgreSQL 走引擎级 advisory lock，不受此限）。
> 回收过的行 id 只报不修——墓碑与活行不可能都对，该留哪一个只有站长说得清。

### 2.6 备份与恢复

数据全在两个命名卷（`docker volume ls | grep skin`）：

| 卷 | 内容 | 备份方式 |
|---|---|---|
| `skin-data` | textures/、sign-key.pem、oidc-key.pem、plugin-secrets.key、account-secrets.key、themes/、union 密钥、logs/、backups/ | 见下 |
| `skin-db` | 内置 MySQL 数据（外部库模式无此卷，用你自己的 mysqldump 方案） | `mysqldump` |

```bash
# skin-data 整卷备份（sign-key.pem 丢失 = 全网皮肤失效，务必纳入定期备份）
docker run --rm -v <项目>_skin-data:/data -v /backup:/backup alpine \
  tar czf /backup/skin-data-$(date +%F).tgz -C /data .

# 内置库逻辑备份
docker compose exec db sh -c 'exec mysqldump -uskin -p"$MYSQL_PASSWORD" skin_nexus' \
  | gzip > /backup/skin_nexus-$(date +%F).sql.gz

# 恢复：停站 → 解包回卷 / 导入 SQL → 起站
```

> `sign-key.pem` 是纹理签名私钥（**首次启动自动生成**，RSA-4096），建议额外**加密后异地**备份一份；
> `oidc-key.pem` 与它分离（免密登录 token 专用），**仅在 `SKIN_OIDC_ENABLED=true` 时生成**——
> OIDC 关闭时文件不存在属正常，开启后首启自动生成。两钥互不代替，都纳入备份。
> `account-secrets.key` 是账号两步验证（TOTP）密钥密文的加密钥匙（首次启动自动生成；设置了
> `SKIN_PLUGIN_SECRET_KEY` 时改用该 env 值、不落此文件）。丢了它，已开启两步验证的账号无法校验
> 验证码——用管理员面板「重置两步验证」或 CLI `disable-2fa` 让玩家重新绑定即可恢复。

服务器接入的租户、服务器、策略、白名单、封禁、事件、凭据摘要/吊销状态与删除期限都在数据库备份中。`skin-data` 还需覆盖插件主密钥 `plugin-secrets.key`；可选 verify-proxy 的凭据文件与私有 CA 不在数据库内，必须单独加密备份并限制为 owner-only。备份不包含任何可恢复的 credential secret 明文。

**恢复演练状态**：SQLite 已由 `TestServerAccessSQLiteRestoreDrill` 真正执行关闭、复制文件、删除原文件、复制恢复、重新打开，并核验 deleting/suspended/revoked 状态与策略、白名单、封禁、事件。MySQL/MariaDB 与 PostgreSQL 部分提供隔离环境中的逻辑备份、恢复与恢复后验收 runbook；执行结果由操作环境记录，本文不把 SQLite 结论外推为其他引擎的验收。

#### SQLite 文件恢复

停应用后再复制，避免把仍在写入的 WAL 当作完整备份。下列路径均为占位符，替换成实际持久卷；`sqlite3` 是宿主机工具，未安装时可在停止应用后完整复制主库及同目录 `-wal`/`-shm` 文件。

```bash
SQLITE_DB=/var/lib/skin-nexus/skin.db
BACKUP_DIR=/backup/serveraccess/sqlite-$(date +%F)
install -d -m 700 "$BACKUP_DIR"
# 先停止 skin-nexus；不要用第二个进程同时写 SQLite。
sqlite3 "$SQLITE_DB" 'PRAGMA wal_checkpoint(TRUNCATE);'
cp -p "$SQLITE_DB" "$BACKUP_DIR/skin.db"
sha256sum "$BACKUP_DIR/skin.db" > "$BACKUP_DIR/skin.db.sha256"

# 恢复到原路径前保留旧文件，核对备份校验和后停应用。
sha256sum -c "$BACKUP_DIR/skin.db.sha256"
cp -p "$SQLITE_DB" "$SQLITE_DB.before-restore"
cp -p "$BACKUP_DIR/skin.db" "$SQLITE_DB"
# 启动后执行下方验收；失败时停应用并恢复 before-restore 文件。
```

自动验收命令（从 `server/` 目录执行，测试只使用临时目录，不碰运行库）：

```bash
go test -count=1 ./internal/store -run TestServerAccessSQLiteRestoreDrill -v
```

#### MySQL / MariaDB 逻辑备份与恢复

使用独立备份账号，口令通过安全环境或凭据文件提供，不写进命令历史。下列命令在 Bash 中执行：`SOURCE_CNF` 是源库备份凭据，`RESTORE_CNF` 必须连接一次性/隔离实例，绝不能指向生产实例；恢复账号只授权访问该实例的目标库。两个凭据文件均应限制为 `chmod 600`。

```bash
set -euo pipefail
SOURCE_DB=skin_nexus
RESTORE_DB=skin_nexus_restore
SOURCE_CNF=/etc/skin-nexus/backup.cnf
RESTORE_CNF=/etc/skin-nexus/restore.cnf
BACKUP_DIR=/backup/serveraccess/mysql-$(date +%F)
BACKUP_FILE="$BACKUP_DIR/skin_nexus.sql.gz"
install -d -m 700 "$BACKUP_DIR"

# 不使用 --databases：只导出表，不生成 CREATE DATABASE / USE，避免导入时切回源库名。
mysqldump --defaults-extra-file="$SOURCE_CNF" \
  --single-transaction --quick --routines --events --hex-blob --no-tablespaces \
  "$SOURCE_DB" | gzip > "$BACKUP_FILE"
sha256sum "$BACKUP_FILE" > "$BACKUP_FILE.sha256"
sha256sum -c "$BACKUP_FILE.sha256"

# 导入前只读核对实例、端口与账号；确认 RESTORE_CNF 属于隔离环境，不是生产。
mysql --defaults-extra-file="$RESTORE_CNF" --batch --skip-column-names \
  --execute='SELECT @@hostname, @@port, CURRENT_USER();'

# 拒绝包含数据库切换语句的备份；正常的不带 --databases 导出不会命中。
if gzip -dc "$BACKUP_FILE" | grep -E '^[[:space:]]*(CREATE|DROP)[[:space:]]+DATABASE|^[[:space:]]*USE([[:space:]]|$)' > /dev/null; then
  printf '%s\n' ' refusing dump containing database-level statements' >&2
  exit 1
fi

# 在隔离实例创建一次性空库；若已由管理员建好并确认为空，跳过本行。
mysql --defaults-extra-file="$RESTORE_CNF" \
  --execute="CREATE DATABASE \`$RESTORE_DB\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"

# 停应用后再导入；mysql 的 --database 固定选择隔离目标库。
gzip -dc "$BACKUP_FILE" | mysql --defaults-extra-file="$RESTORE_CNF" --database="$RESTORE_DB"
```

若隔离实例内必须恢复原库名，将 `RESTORE_DB` 设为 `skin_nexus`，但仍只能使用隔离实例的 `RESTORE_CNF`。验收通过后再由应用 DSN 指向恢复库；不要把包含 `CREATE DATABASE` / `USE` 的整库导出直接导入同名生产实例。

MariaDB 使用同一 MySQL 线协议与 DSN 形状。备份/恢复后都要检查 `schema_migrations`、`sa_*` 行数与吊销/删除状态；不要靠导出文件里是否出现 `secret_hash` 判断备份完整性。

#### PostgreSQL 逻辑备份与恢复

`pg_dump` 使用自定义归档，恢复到新建的空库；不要对生产库直接执行 `--clean`。

```bash
BACKUP_DIR=/backup/serveraccess/postgres-$(date +%F)
install -d -m 700 "$BACKUP_DIR"
pg_dump --format=custom --dbname=skin_nexus --file="$BACKUP_DIR/skin_nexus.dump"
sha256sum "$BACKUP_DIR/skin_nexus.dump" > "$BACKUP_DIR/skin_nexus.dump.sha256"

# 在一次性环境创建空库，停应用后恢复并核验，再切换 DSN。
createdb skin_nexus_restore
pg_restore --dbname=skin_nexus_restore "$BACKUP_DIR/skin_nexus.dump"
```

#### 恢复后验收

1. 校验备份文件摘要，确认迁移标记覆盖 `0036_serveraccess_lifecycle.sql`。
2. 对比恢复前后的全局用户、角色、纹理数量与关键引用；租户删除不得级联全局身份。
3. 对吊销凭据发起验证应为 404；deleting 租户的服务器应为 suspended，凭据应为 revoked，请求/截止时间保持不变。
4. 用未到期与已到期两个样本验证平台删除门禁；不要为验收提前删除需要保留的租户。
5. 核对签名私钥、OIDC 私钥、插件主密钥与 proxy 凭据文件已恢复，且文件权限未放宽。
6. 确认应用、反代、WAF、CDN、APM 的 `/v/` 日志与缓存禁令仍生效，再恢复流量。

不要把旧备份直接覆盖到更新状态的生产库：备份可能回滚已吊销凭据或已承诺的删除期限，这类恢复必须作为安全事件审批。

#### 迁移前自动备份与 `backup` 命令

- **SQLite**：启动迁移发现待执行文件时，先写 `<data>/backups/pre-migrate-<UTC>.db`（`VACUUM INTO` 一致性快照，保留最近 3 份）再迁移；备份失败会**中止启动**，宁可不起也不在没有回滚点的情况下迁移。手工立即备份用 `skin-nexus backup [--out <路径>]`（默认 `<data>/backups/manual-<UTC>.db`，不覆盖已存在文件）。`skin-data` 整卷 tar 已覆盖 `backups/` 与 `logs/`。
- **MySQL / PostgreSQL**：应用无法安全快照外部库，升级前按上面的 mysqldump / pg_dump 方案自行导出；`backup` 命令会打印对应命令并以退出码 2 结束，启动日志也会打 WARN 提醒。`doctor` 的 `backups` 一项显示最近一份迁移前快照的文件名与时间（仅 SQLite 会生成）。
- **从快照恢复**：停应用 → 删除原库文件及同目录的 `-wal`/`-shm` → 把快照复制回主库路径 → 用升级前的旧镜像/二进制启动。迁移后新版可能已写入数据，回退前先确认这段数据可以接受丢失。

### 2.7 日志与排错

<details>
<summary><b>诊断模式：面板里的临时开关（最长 24 小时自动关）</b></summary>

> **诊断模式（不是环境变量，是面板里的临时开关）**。默认的通信日志是一条轻量摘要行；超管可以在
> 面板「访问日志」里开一个**最长 24 小时、到期自动关闭**的诊断窗口（选项 `access_detail_until`），
> 开着时同一请求另存一行明细：状态码、耗时、上游错误码、`User-Agent`/`X-Request-Id`、正文节选，
> 以及窗口内的令牌原文。三条要知道的：① **只有超管的网页会话能开关**，`X-Admin-Token` 一律 403——
> 事后要能回答"谁在什么时间把全站凭据写进了日志"；② 明细行按面板 `access_detail_retention_days`
> （默认 90 天）清理，但**带凭据的行另按固定 24 小时抹掉凭据列**，那个旋钮管不到它：90 天是日志的
> 保留期，不是把可用登录态存一个季度的许可；③ 日志读取面**不回吐凭据值**，只告诉你这一条有没有；
> ④ 正文节选在**落库前**就把 `password` / `*Token` / `secret` 这类字段的值抹成 `[redacted]`（键名与
> 其余字段留着，那才是排查要看的），认不出的正文形状一律整段丢下不猜——认证与登录的请求体里本来就有口令，
> 而正文跟的是保留期而不是那 24 小时。关掉窗口后明细不再新增，摘要行的"令牌不进日志"规则从头到尾没变。
> 面板读取（`/api/admin/v1/access-log/details`）对所有管理员开放，开关只认超管的网页会话。

</details>

```bash
docker compose logs -f skin-nexus          # 应用日志
docker compose logs --tail 50 db          # 内置库日志
```

**文件日志与轮换**：服务启动后同时把日志写一份到 `<data>/logs/skin-nexus.log`（文件 0600、目录 0700），
按大小轮换为 `.1`…`.N`（N 为保留份数）。默认单文件 10 MB、保留 5 份，可在面板「站点设置 → 日志文件」
调 `log_max_file_mb`（1–100）与 `log_max_files`（2–20）——保存即生效，调小会立刻裁掉多余旧文件。
写文件失败不影响请求（只在 stderr 每 60 秒提醒一次）；`logs/` 建不出来时退回仅 stderr，容器 stdout 照常。

**面板里的日志与诊断包**：「运行状态 → 服务日志」查看 `<data>/logs` 下的日志，支持级别与关键字筛选、
「加载更早」（按文件 + 偏移游标反向翻页，单次最多 500 行，单次扫描上限 8 MB）以及 5 秒自动刷新。
同页「导出诊断包」下载 `skin-nexus-diagnostics-<UTC>.zip`，固定 7 个文件：`summary.json`、
`settings.json`、`env.json`、`plugins.json`、`jobs.json`、`logs/tail.log`（最近 2 MB）、`README.txt`。
导出前统一脱敏：数据目录路径、URL 里的用户信息、查询里的 `token`/`code`/`secret`、Bearer、JWT、
邮箱与公网 IP 换成占位符；私网与环回地址保留；secret 设置项只写「是否已设置」不写值。**对外发送前
请先解压逐个文件看一遍**（包内 `README.txt` 写了同一份规则）；每次导出写审计 `diagnostics_export`。

| 现象 | 处理 |
|---|---|
| 容器反复 unhealthy | 看日志：DSN 不通 / 密码错最常见；`docker compose exec skin-nexus wget -qO- http://127.0.0.1:8080/healthz` 单独验证 |
| 启动报 migration 失败 | 非空库但缺表/结构漂移时追踪式迁移会报错退出——先备份再看日志定位文件，勿手改 `schema_migrations` |
| 外部库连不上 | 网络模式与 DSN 主机对不上（host 模式配 `127.0.0.1`、桥接模式配 `172.17.0.1` 或内网 IP）；MySQL 账号需有建表权限（自动迁移用） |
| 页面是占位页 | `web/dist` 缺失——确认拉的是 GHCR 镜像而非残缺自构建 |
| 玩家说游戏里没有皮肤，网页上一切正常 | 先按顺序排三件事：①启动器有没有接外置登录（地址填的是 `/api/yggdrasil`）②站点地址是不是对外可访问的（面板「运行状态 → 部署自检」的「站点地址」一行会把进程值 / option / env 并排吐出来）③该账号是否还没通过邮箱验证——**但「网页一切正常」这一条本身就能排除它**：验证门开着且宽限期已过时，进服与网页的身份操作是同一次判定拦的，玩家那边会直接落在验证引导屏。要确认门的实际状态，看「运行状态 → 部署自检 → 邮箱验证门」那行的未验证账号数与宽限天数。玩家侧的同一份说明在 `/help` |
| 注册/登录突然全量被拒 | 认证限流与失败锁定按 IP 与账号分别计数（`SKIN_RATE_LIMIT_AUTH`、`SKIN_LOGIN_FAIL_LIMIT`）。**反代后没转发真实 IP 时，所有玩家共享网关那一个 IP**——先按 §三 CDN/反代小节把头交付回去，再看是否被限；「请 N 秒后再试」是账号锁定，等或让管理员重置 |
| 找回密码邮件收不到 | 面板「运行状态 → 部署自检 → 邮件服务」：没配 SMTP 会直说「站点还没有配置发信账号，请先在设置里填好 SMTP」；只填了服务器地址、没填发件地址会报红（这一种最坑：面板能保存成功，但一封都发不出去）。同处点「发送测试邮件」真发一封到你自己账号的邮箱；失败的原始原因写进服务日志与审计。挂死的 SMTP 现在最迟 12s 给出结论（面板那侧 20s 就会放弃，等太久只会让人以为没反应） |
| 测试邮件报「这个邮箱地址收不到信」 | 收件人是你自己账号的邮箱，而它还是占位地址（旧安装向导留空邮箱时写的 `admin@localhost`）。到个人资料或用户管理把它改成真实邮箱再试；占位地址在拨号前就被拒，不会浪费一次 SMTP 往返 |
| 邮件发得出但进垃圾箱 | 看「部署自检 → 邮件域名解析（SPF / DMARC）」：缺哪条补哪条（见上文「邮件投递」）。DKIM 去服务商后台开启。查询报「没读到结果」时先确认服务器能出网做 DNS，再点重新检查 |
| 上传材质被拒：内容曾被判定违规 | 一份字节被判违规并彻底删除后就永久封禁，重传（含私有导入、含换了账号）统一 403 `texture.violation_reupload`。普通删除不受影响：只有删除时带违规判定的才会。误判要解禁得在数据侧处理——面板故意没做这个入口，解除判定需要说清是谁撤了谁的结论（见 [`compat-matrix.md`](compat-matrix.md) §4） |
| 首次启动就 fatal `no *.sql found in migrations/…` | 裸二进制的工作目录没指对：迁移树默认 `./migrations`（相对启动目录）。给 `SKIN_MIGRATIONS_DIR` 一个**绝对路径的树根**（不是 `sqlite`/`mysql` 子目录），或按 §五 把工作目录设在能同时读到 `web/dist` 与 `migrations/` 的位置。Docker 镜像里路径是内置的，不受影响 |
| 安装向导提交后回 503「数据库尚未建表」 | 忘了开 `SKIN_AUTO_MIGRATE=true`（旧行为是撞在第一条 INSERT 上、回一句「昵称或邮箱已被占用」，把人往错的方向带）。启动时自动建表，或先跑一次 `skin-nexus migrate`；此时站点什么都没写，开好再重填向导即可 |

### 2.8 用宝塔面板管这一套（Docker 管理器）

面板的「Docker」菜单只是 `docker` + `docker compose` 的一层壳，**镜像与卷与 §2.1~§2.5 完全同一套**，
不存在「面板版」与「命令行版」两种部署。已经用面板装好 Docker 的机器，直接照下面走。

1. **放文件**：目录自己定，示例用 `/opt/skin-nexus`。把 §2.1 的
   `docker-compose.yml` 与该文件同目录的 `.env` 放进去（`.env` 里至少写 `SKIN_BASE_URL`、`SKIN_IMAGE_TAG`、
   数据库口令）。
2. **起服务**：面板「Docker → Compose」里**只列在面板中创建的项目**；命令行建的目录不会出现在列表里，
   这不是故障。在项目目录里执行一次即可，之后仍然可以用面板启停容器：

   ```bash
   cd /opt/skin-nexus && docker compose up -d
   docker compose ps                       # 应用是 Up，内置 db 是 Up (healthy)
   ```

   （镜像里没给应用容器挂 healthcheck，健康检查只加在 db 上；验证应用本身用
   `docker compose exec skin-nexus wget -qO- http://127.0.0.1:8080/healthz`，见 §2.7。）

3. **域名与证书**：面板「网站 → 添加站点」建一个**纯静态**站点绑域名，然后在站点设置里
   「反向代理 → 添加反向代理」，目标 URL `http://127.0.0.1:8080`，发送域名 `$host`。
   证书走站点设置「SSL → Let's Encrypt」，需要域名已解析到本机且 80 端口可达；签完再打开「强制 HTTPS」。
   反代头与真实 IP 的写法与 §三 完全一致（`X-Forwarded-Proto` 决定 Ali-Texture 地址是否 https）。
4. **反代之后不要把 8080 摊在公网**：仓库自带的 `docker-compose.yml` 默认写的是 `'8080:8080'`（所有网卡），
   文件里那行注释给的就是面板场景的写法——把它改成 `'127.0.0.1:8080:8080'` 再 `up -d`，玩家只从 443 进来。
   否则玩家实际拿到的是无 TLS 的站点，而且绕过反代会让面板「安全与限流 → CDN 加速开关」
   （`cdn_enabled` / `cdn_headers`，见 §三）那组设置失效。
   面板的系统防火墙/安全组里放行的也只需要 80/443。
5. **更新与回退**：`.env` 里把 `SKIN_IMAGE_TAG` 钉成 `sha-<完整提交号>` 而不是 `latest`，
   出问题时能说清线上是哪个提交（CI 只在 `main` 推送时构建镜像，打 tag 不触发，所以 `latest` 只反映提交）。

   ```bash
   cd /opt/skin-nexus
   cp .env .env.bak                                    # 改配置前先备份
   sed -i 's/^SKIN_IMAGE_TAG=.*/SKIN_IMAGE_TAG=sha-新提交号/' .env
   docker compose pull skin-nexus && docker compose up -d
   docker compose logs --tail 30 skin-nexus            # 迁移水位有无报错
   ```

   升级后先到管理面板「运行状态 → 部署自检」看七项是否全绿，尤其是「数据库迁移」；
   回退只需把 tag 改回旧提交号再 `up -d`（数据在 named volume 里，跟镜像无关）。
6. **日志**：面板「Docker → 容器 → 日志」等价于 `docker compose logs -f skin-nexus`。

> 注意 `.env` 的行尾：面板编辑器保存下来的文件可能没有行尾换行，用 `echo 'K=V' >> .env` 会把上一条粘进同
> 一行（`sed -i` 改单行不受影响）。改完 `cat -A .env | tail -5` 确认一眼，省一次启动失败。

### 2.9 维护模式与命令行应急入口

**维护模式**：面板「站点设置 → 站点维护」三个开关（也可命令行 `maintenance on`），对选项做
2 秒缓存后热读——面板或命令行改完数秒内生效，不用重启容器。

- 开启后**管理员照常使用全站**（登录着管理员账号的浏览器），页头下方有维护提示条链接回设置页。
- 访客的页面（`/`、皮肤库、用户中心、`/admin*` 等）回 **503** 内联维护页：站名、`maintenance_message`
  的 Markdown 说明（留空则用默认文案）、60 秒自动刷新、管理员登录链接 `/login`；`/api/*` 回 503
  JSON（错误码 `maintenance.site`）。
- 保持开放：`/login`、`/forgot-password`、`/reset-password`、`/email-verify`、登录/找回密码/邮箱
  验证/登出等认证接口、`/api/v1/setup*`、`/api/v1/site-config`、`/api/v1/me`、`/healthz`、`/metrics`、
  `/sitemap.xml`、`robots.txt`、`llms.txt`、IndexNow key 文件与前端静态资源——管理员随时能登进来。
- **游戏协议默认照常**（`maintenance_block_protocols` 关闭）：Yggdrasil、纹理/头像/预览、
  CustomSkinAPI 等不受影响，玩家照常进服；勾选「维护期间同时停用游戏协议」后这些端点一并回 503，
  其中 `/api/yggdrasil/*` 沿用冻结错误体 `ForbiddenOperationException`（见
  [compat-matrix.md](compat-matrix.md) §4）。
- 所有维护响应带 `Cache-Control: no-store`；关掉开关即恢复。

**命令行**（Docker 里 `docker compose exec skin-nexus /app/skin-nexus <命令>`；源码部署直接跑二进制）：

| 命令 | 作用 |
|---|---|
| `help` / `<命令> -h` | 列出全部子命令与单个命令的参数；未知子命令打印用法并退出码 2（不会误启服务） |
| `doctor [--json]` | 只读体检（十一项）：配置、未识别的 `SKIN_*` 变量、数据库引擎版本、待执行迁移、数据目录可写（含已创建的 `logs` 目录，未创建不算错）、最近一份迁移前备份、前端静态资源、Yggdrasil 签名密钥指纹、信任 keyring、SMTP 配置（不联网）、插件清单；打 `fail` 时退出码 1，`--json` 输出 `{checks:[{id,state,detail}]}` |
| `backup [--out <路径>]` | 手工写一份 SQLite 快照（默认 `<data>/backups/manual-<UTC>.db`，不覆盖已存在文件）；MySQL/PostgreSQL 打印各自的导出命令并退出码 2 |
| `set-password <邮箱\|昵称\|uid>` | 重置用户密码。新密码只从 stdin 读一行（≥8 字符，不走命令行参数以免进 shell 历史）；成功后吊销该用户的全部网页会话、Yggdrasil 令牌与 OIDC 授权，并写审计 `cli_set_password` |
| `disable-2fa <邮箱\|昵称\|uid>` | 清除该用户的两步验证绑定与全部备用码（玩家丢了验证器和备用码时的逃生口）；不动会话与令牌，写站内通知与审计 `cli_disable_2fa` |
| `disable-captcha` | 关闭人机验证（`captcha_provider` 置 `none`）并保留已保存的站点密钥/密钥；写审计 `cli_disable_captcha`（服务商异常或密钥填错时的逃生口）；已关闭时为 no-op |
| `clear-custom-code` | 清空 `custom_css` / `custom_js` / `custom_head_html` 三项自定义代码，其他外观设置不动；写审计 `cli_clear_custom_code`（自定义代码把页面弄坏时的逃生口） |
| `maintenance [on\|off\|status]` | 开关/查看维护模式（默认 `status`：打印开关、协议开关与说明摘要）；变更写审计 `cli_maintenance` |

示例：

```bash
docker compose exec skin-nexus /app/skin-nexus doctor --json
docker compose exec skin-nexus /app/skin-nexus maintenance on
printf '%s\n' 'new-password-here' | docker compose exec -T skin-nexus /app/skin-nexus set-password admin@example.com
docker compose exec skin-nexus /app/skin-nexus disable-2fa admin@example.com
docker compose exec skin-nexus /app/skin-nexus disable-captcha
docker compose exec skin-nexus /app/skin-nexus clear-custom-code
docker compose exec skin-nexus /app/skin-nexus backup --out /data/backups/pre-upgrade.db
```

**死信任务**：面板「管理 → 任务队列」列出插件任务（批量导入等）的进度与失败原因；失败行可单独
重试或删除，也可「重试全部失败 / 删除全部失败」（只处理打开页面那一刻已存在的失败任务），支持按
状态、插件筛选与「只看失败」。插件没加载时它的任务无法重试（会提示所属插件未加载），需要先让插件
恢复加载。

### 2.10 两步验证与登录设备（账号安全）

玩家在「个人资料 → 账号安全」自行开启 TOTP 两步验证（RFC 6238：HMAC-SHA1、6 位、30 秒、±1 步）；
确认时一次性显示 10 个备用码（仅网页可用），同一区域可查看并撤销登录设备。

**启动器怎么填**（开启了两步验证的账号）：

- HMCL / PCL2 等使用外置登录（authlib-injector）的启动器只有一个密码框：填「原密码 + 当前 6 位
  验证码」，**直接拼接、不加空格**（例：密码 `hunter2` + 验证码 `123456` → `hunter2123456`）。
- 备用码不能用于启动器登录；`refresh` 不要求密码，已登录的启动器到令牌到期前不受影响。
- 填错时登录接口仍回冻结的 403 `ForbiddenOperationException`，`errorMessage` 是本地化提示
  （说明拼接规则，不含密码或验证码）；失败次数与网页共用 `2fa:<uid>` 锁定，锁定后回 429 +
  `Retry-After`。细节见 [compat-matrix.md](compat-matrix.md) §4。

**排障**：玩家丢了验证器和备用码时，管理员在「管理 → 用户管理」对应行点「重置两步验证」
（`DELETE /api/admin/v1/users/{id}/2fa`，审计 `user_2fa_reset`），或在服务器上运行
`skin-nexus disable-2fa <邮箱|昵称|uid>`（审计 `cli_disable_2fa`）。两种方式都会清掉 TOTP 绑定与
全部备用码并写站内通知，玩家下次登录只需密码即可重新绑定。TOTP 密文用 `account-secrets.key`
（或 `SKIN_PLUGIN_SECRET_KEY`）加密，务必随数据卷备份——丢失后同样走上面的重置途径恢复。

### 2.11 人机验证（CAPTCHA）

注册、密码登录、找回密码三个未登录入口可选开启人机验证（**默认关闭**）：管理员在「管理 → 站点设置 →
验证码（人机验证）」选服务商并填好站点密钥与密钥后**保存即生效、无需重启**；服务商与两个密钥全填
才启用，半填或选 `none` 等于关闭（不会误开）。

| 设置键 | 说明 |
|---|---|
| `captcha_provider` | `none`（默认）/ `turnstile` / `hcaptcha` / `recaptcha` |
| `captcha_site_key` | 公开站点密钥，启用后随 `/api/v1/site-config` 下发浏览器渲染挂件 |
| `captcha_secret_key` | 服务端校验用的密钥；只写不读，面板/接口/审计都不回显（留空表示保持原值，清除需显式操作） |
| `captcha_recaptcha_invisible` | 仅 reCAPTCHA：勾选后为隐形模式（提交时才触发验证），需与站点密钥类型一致 |

- **校验方式（fail-closed）**：服务端用各家 `siteverify` 端点核对令牌（10 秒超时）；空令牌或超长
  令牌不发网络请求。超时、非 200、响应形状异常、服务商内部错误或本站密钥被拒（如
  `invalid-input-secret`）一律按「不可用」拒绝（HTTP 503 `captcha.unavailable`），不会放行；令牌
  被拒，或服务商报告的主机名与站点 `site_url` 的主机名不符（hCaptcha 允许其注册域或
  `not-provided`）判失败（403 `captcha.failed`）；缺 `X-Captcha-Response` 请求头 400
  `captcha.required`。校验在认证限流与数据库写入之前，失败请求不占登录失败次数、不落库。
- **CSP 自动放行**：启用或切换服务商时，页面 `Content-Security-Policy` 自动追加该服务商所需源
  （Turnstile：`https://challenges.cloudflare.com`；hCaptcha：`https://hcaptcha.com` 与
  `https://*.hcaptcha.com`；reCAPTCHA：`https://www.recaptcha.net` 与 `https://www.gstatic.com`），
  保存立即生效；关闭后页面策略恢复原样。若前面挂了会改写响应头的 CDN/反代，请确认它不会把这些源
  删掉（见下文「CDN 场景」）。
- **自测**：设置页验证码组内嵌挂件，先完成挂件验证再点「测试验证码」，服务端按正式流程核对并返回
  通过（附服务商报告的主机名）或未通过（分类、错误码、主机名）；该调用不写审计（只记服务端日志：
  provider/category/code，不含令牌与密钥）。
- **排障 / 逃生口**：服务商不可达、密钥填错或临时想关掉时，除在面板把服务商改回 `none`，还可运行
  `skin-nexus disable-captcha`：只把开关置回 `none`，已保存的站点密钥与密钥保留（重开不用重填），
  写审计 `cli_disable_captcha`（记下关闭前的服务商）；已关闭时再运行打印
  `captcha is not enabled; nothing changed` 且不重复审计。

### 2.12 通行密钥（Passkey / WebAuthn）

玩家可用系统自带的指纹、面容、Windows Hello 或手机扫码代替密码登录网页（**默认关闭**，增强面功能）。

- **开启前置条件**：管理员在「管理 → 站点设置 → 安全与限流」打开 `passkey_enabled`，**保存即生效**
  （无新增 env；保存时会校验站点地址）。要求生效的站点地址（`site_url`，未设置时回落到
  `SKIN_BASE_URL`）是 `https://主域名[:端口]`，本机调试允许 `http://localhost[:端口]`；**IP 地址站点
  不支持**（WebAuthn 的 RP ID 必须是域名）。`site_url` 在启动时解析，改域名需重启，且 **更换站点
  域名会使已登记的通行密钥全部失效**（凭据绑定原主机名），玩家需在新域名下重新登记。
- **玩家侧**：个人资料 → 账号安全 → 「通行密钥」可添加、重命名、删除；开启 `passkey_enabled` 且浏览器
  支持 WebAuthn 时，登录卡出现「使用通行密钥登录」。登记要求可发现凭据（resident key）、
  attestation `none`、UV required；每次登记前需 10 分钟内通过密码（开启两步验证时连同验证码）复核。
  删除最后一个通行密钥受「最后登录方式」守卫：账号无密码且无第三方绑定时拒绝（409
  `passkey.last_method`）。
- **登录**：`POST /api/v1/login/passkey/begin` 与 `/finish`（匿名、按 IP 滑动窗口限流 + 失败锁定，
  `skin_pk` HttpOnly cookie 绑定 5 分钟单次 ceremony，校验同源）。登记与登录仪式都要求用户验证
  （UV，如指纹、面容、Windows Hello）：**只有断言通过 UV 的通行密钥登录才跳过两步验证**，
  不带 UV 的断言会被拒绝且不发会话，仍过封禁检查与 `auth.login.check` 插件 guard。签名计数必须前进，计数不增
  按疑似克隆拒绝登录（401 `passkey.verification_failed`，写审计 `passkey_clone_detected`），且不更新
  上次使用时间。Yggdrasil / 启动器登录不受影响。
- **管理逃生口**：「管理 → 用户管理」新增「通行密钥」列（数量）；玩家丢了设备可在对应行点
  「重置通行密钥」（`DELETE /api/admin/v1/users/{id}/passkeys`，沿用内联守卫：不可操作自己或同级/
  更高权限账号），清空全部通行密钥与待完成 ceremony，写站内通知与审计 `user_passkeys_reset`。
  通行密钥存 `user_passkeys` 表（凭据 ID 唯一键、公钥与计数），ceremony 存 `passkey_ceremonies`
  表并由后台任务每 6 小时清理过期行；备份策略与其它表相同。
- **反代 / 排障**：浏览器地址栏必须是 https（TLS 在反代终结时 `site_url` 写 https 公网地址），
  反代/WAF 不要拦截 `/api/v1/me/passkeys*` 与 `/api/v1/login/passkey/*` 的 JSON 请求；登录卡不显示
  按钮时先查 `passkey_enabled`、站点地址是否满足前置条件、浏览器是否支持 WebAuthn。

### 2.13 场景合影

「管理 → 站点设置 → 场景合影」，**默认关闭**，保存即生效。打开后顶栏多出「合影」（`/photo`）：选一个场景，
按场景的站位最多请三个人站进去，再保存成 PNG。人物取自访客自己的角色、衣柜，或公开的皮肤库；合成在浏览器里完成，不上传、不落库。

| 设置键 | 说明 |
|---|---|
| `group_photo_enabled` | 开关，默认 `0` |
| `group_photo_scenes` | 每行一张图：`场景名称 \| 图片地址 \| 天色`。天色写 `day` / `dusk` / `rain` / `night`（也认「晴日、傍晚、雨天、晴夜」），不写表示各种天色通用；同名的几行算同一个场景 |

- 一个场景都没配置时，用站内自带的四种天色布景。启用中的主题包可以自带场景（`docs/theme-spec.md` §2），排在这些后面。
- **图片放在别的网站时**，对方要返回 `Access-Control-Allow-Origin`；没有的话画面照常显示，但浏览器不允许导出，
  页面会说明原因并停用保存。最省事的做法是放进主题包，随本站同源提供。
- 仓库里的 `examples/themes/sample-gallery/` 是一个只带图片的虚构插画样例主题包（四个合影场景、首页四种天色背景、顶栏标志），不改配色。用法：把目录里的文件打成 zip，在
  「管理 → 外观」上传并启用；或把目录放进 `data/themes/` 后重启。然后打开上面的开关。

## 三、Nginx 反代（前置 HTTPS 证书）

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}
# /textures/ 大流量可让 nginx 直读数据卷目录绕过后端（可选）：
# location /textures/ {
#     alias /var/lib/docker/volumes/<项目>_skin-data/_data/textures/;
#     add_header Cache-Control "public, max-age=31536000, immutable";
# }
```

> `X-Forwarded-Proto` 必传：ALI 响应头的协议判断依赖它。
>
> `X-Forwarded-For` 同样必传：注册按 IP 计数（`regs_per_ip`）与 `users.ip` 记录、
> 认证限流窗口都走 `ygg.ClientIP`。缺了它，容器看到的对端全是反代地址——
> **全站共享一个计数桶，第三个注册就把所有人挡在门外**，且所有账号的 `ip` 列
> 都会记成同一个值（切流后追溯困难）。服务端只在对端处于信任区时才采信 XFF 的
> **最后一跳**（防伪造绕限流）：默认信任区是 loopback + RFC1918，够同机反代用；容器端口
> 若被别的机器摸得到，请用 `SKIN_TRUSTED_PROXIES` 收成实际反代网段。所以反代必须用
> `$proxy_add_x_forwarded_for` 或 `$remote_addr` 追加真实地址，不要透传客户端原样头。
>
> `X-Real-IP` 默认不读取；开启 CDN 开关后才按配置的头顺序读取（见下）。

### 安全响应头（服务端已内置，反代不必再加）

每个响应都带：`X-Content-Type-Options: nosniff`、`Referrer-Policy: same-origin`、
`X-Frame-Options: DENY`、`Permissions-Policy`（相机/麦克风/支付/USB 等本站用得到的能力一律关掉），
以及一条 `Content-Security-Policy`：脚本与样式只允许同源（外加内联，见下）、图片同源或 http(s)、
`frame-ancestors 'none'`（禁被嵌套，与 `X-Frame-Options` 同义）、`object-src 'none'`、
`base-uri 'self'`、`form-action 'self'`。

`Strict-Transport-Security: max-age=31536000` 也在这里下发，但**只在方案是 https 时**——
判据是这条连接本身是 TLS，或反代传来 `X-Forwarded-Proto: https`。纯 http 的站（内网、
直连容器端口、证书掉了）要是收到这条，浏览器就会强行 https 回访，站长等于把自己锁在门外，
所以它不能是无条件的。**反代不要再自己加这一条**：两处都加就是两个值，浏览器只认一个，
而哪一个生效没人看得出来。

**CSP 有意允许 `'unsafe-inline'` 的 script/style**：「自定义 CSS/JS」「主题包」「插件 bundle」
是站长主动安装的功能，都靠内联。所以这条策略不是「装了恶意插件包也能挡住」的防线，
而是其余一切的边界。要上严格 CSP（nonce/hash）就得同时放弃内联自定义 JS，
那是产品取舍，不在这里顺手改。

`/plugin-assets/` 与 `/theme-assets/` 里**以 HTML 文档返回**的响应额外带
`Sandbox: allow-scripts allow-forms`（与面板 iframe 的 `sandbox` 同一组标记）：
有人直接访问第三方包里的 HTML 时，那份文档跑在隔离源里，带不上本站会话。
CSS/JS 这类子资源**不带**这个头——浏览器对「子资源的 sandbox 作用在谁身上」语义并不一致，
不如只处理确定有意义的那一类。

反代/CDN 若也加同名头，值是**追加**而不是替换，同一份响应出现两条 CSP 时浏览器取交集，
容易把自己锁死。要么只在服务端配，要么只在最外层配一处。

### CORS 头（服务端只在需要时加，反代不要整块加）

本站只有三类响应需要被**别的站点在浏览器里**读到，服务端自己已经带了
`Access-Control-Allow-Origin`：

| 路径 | 跨源读它的是谁 |
|---|---|
| `GET /api/yggdrasil`（含带斜杠形式） | 联盟 hub 的页面，读 `meta.serverName` 回填成员站名 |
| `GET /api/union/member` | 同上，读 `enabledFeatures` 决定「加入联盟」按钮能否用 |
| `GET /api/union/member/oauth2/` | hub 的授权页，取签名公钥（这条还要求 Origin 是具体值） |
| `GET /{player}.json` | 第三方页面的公共档案接口 |

其余全是同源使用：页面、`/textures/`、`/preview/`、`/api/v1/*` 都不需要 CORS，
`<img>` 取图片也不受它约束。

反代若照常见教程给整个站点加一整块——

```nginx
add_header Access-Control-Allow-Origin *;
add_header Access-Control-Allow-Methods 'GET, POST, OPTIONS, PUT, DELETE';
add_header Access-Control-Allow-Headers 'DNT,User-Agent,X-Requested-With,If-Modified-Since,Cache-Control,Content-Type,Range,Authorization';
add_header Access-Control-Expose-Headers 'Content-Length,Content-Range';
```

那么上表四条路径会得到**两个** `Access-Control-Allow-Origin`（nginx 一个 + 服务端一个）。
CORS 的这些头只允许单值，浏览器把整条响应丢掉——**网络面板看到的是 200，页面拿到的却是失败**，
控制台原文：

```
The 'Access-Control-Allow-Origin' header contains multiple values '*, *',
but only one is allowed.
```

后果不止站名显示不出来：`/api/union/member/oauth2/` 服务端按要求回具体 Origin 并带
`Access-Control-Allow-Credentials: true`，nginx 又叠一个 `*`——重复值和「带凭据时不许用 `*`」
两条同时踩中，从 hub 发起的本站登录也一起坏掉。这块 blanket 头帮不到任何同源页面，
只把真正需要 CORS 的路径全打断，所以修法是**删掉它**，不在服务端将错就错。

**先定位再动手**——这块头通常**不在站点配置里**。三条实测线索，按顺序排查：

1. **它只在请求带 `Origin` 时出现**（不带 `Origin` 一条也没有），且不管 Origin 是谁都回固定的 `*`。
   裸的 `add_header Access-Control-Allow-Origin *;` 是无条件的，所以它一定是包在
   `if ($http_origin)` 里、或由某个模块在响应阶段注入。
2. **它出现在连 nginx 都没有代理的响应上**。打一个会被拦掉的敏感路径，看那张拦截页：
   ```bash
   curl -sS -D - -H 'Origin: https://example.org' 'https://你的域名/.git/config' | head -20
   ```
   这张页若是宝塔「网站防火墙」的 403（`<title>网站防火墙</title>`、`Cache-Control: no-store`）
   却也带着那四行 CORS 头，就说明头是 **WAF 模块注入的**，站点配置里根本搜不到。
3. 前两条不排除，再去整棵配置树里找：
   ```bash
   nginx -T 2>/dev/null | awk '/^# configuration file /{f=$3} tolower($0) ~ /access-control/{print f": "$0}'
   ```
   `-T` 会把所有 include 展开并标出归属文件，这是唯一不会漏的查法。

**宝塔实测结论**：那四行（`*` / `GET,POST,OPTIONS,PUT,DELETE` /
`DNT,User-Agent,X-Requested-With,If-Modified-Since,Cache-Control,Content-Type,Range,Authorization` /
`Content-Length,Content-Range`）就是**宝塔 Nginx 防火墙（网站防火墙）里「跨域设置」的默认值**，
由它在响应阶段统一注入，`nginx -T` 搜不到、删站点配置也没用。
关闭位置：面板 → 网站防火墙 → 对应站点 → 跨域/CORS 设置关掉。
本站不需要它——服务端已经按路径带好了正确的那一份（见上表）。
2026-11-09 就是这么修的：关掉之后四条路径的计数变成 `1 / 1 / 1 / 0`，hub 侧站名当场回填。

验收（跨源请求必带 `Origin`，数头出现几次）：

```bash
for p in /api/yggdrasil /api/union/member /api/union/member/oauth2/ /healthz; do
  printf '%s ' "$p"
  curl -sS -o /dev/null -D - -H 'Origin: https://example.org' "https://你的域名$p" |
    grep -ci '^access-control-allow-origin:'
done
```

前三行应为 `1`。`/healthz` 没有跨源消费者，服务端不加 CORS 头：它若也数出 `1`，
说明那块 blanket 头还在原地。

确实需要给某条由 nginx 直接服务的路径（例如直读数据卷的 `/textures/`）开 CORS 时，
只在那条 `location` 里加。`location` 内一旦有了自己的 `add_header`，就不再继承外层那一组，
作用域天然收窄：

```nginx
location /textures/ {
    alias /var/lib/docker/volumes/<项目>_skin-data/_data/textures/;
    add_header Access-Control-Allow-Origin * always;
}
```

同一道理适用于 CDN 层：Cloudflare 的「Transform Rules / Headers」里给
`Access-Control-Allow-Origin` 赋值，效果与 nginx 这块 `add_header` 一样。CORS 头只配一处，
且优先配在服务端——因为只有服务端知道哪条路径的语义需要跨源。

### 反代自己写的 `add_header` 会吞掉上一层那批头

nginx 的 `add_header` 只在**当前层级一条都没写**时才继承上一层那一组。宝塔生成的反代段里带了
`add_header X-Cache $upstream_cache_status;`，于是 `server` 层那批 `add_header` **全部不再下发**——
最常见的受害者是 `Strict-Transport-Security`：写在 `server` 层、看着配好了，实测每个响应都没有。

本站现在把 HSTS 也收进了服务端（只在方案是 https 时下发，见上一节），所以**这条不需要你在
反代里补**；反代里那句 `add_header Strict-Transport-Security ...` 可以删掉，留着也不生效——
但请删掉，否则哪天有人顺手去掉了 `X-Cache` 那行，两处就会同时下发两个同名头，而浏览器只认一个。

验收（服务端下发后，走 https 域名应数出 1）：

```bash
curl -sS -o /dev/null -D - https://你的域名/ | grep -ci '^strict-transport'
```

同理，**别在反代层加响应头**：本站的安全响应头（CSP、`X-Content-Type-Options`、
`Referrer-Policy`、`X-Frame-Options`、`Permissions-Policy`、https 下的 HSTS）全部由服务端下发，
反代只需要传 `Host` / `X-Forwarded-Proto` / `X-Forwarded-For` 三样请求头。
`X-Forwarded-Proto` 尤其不能省——没有它，服务端看到的全是 http，HSTS 就一条都不会发。

### CDN 场景（Cloudflare / 阿里云 CDN 等）

CDN → Nginx → 容器时，XFF 最后一跳通常是 CDN 节点，不是玩家。后台
**安全与限流 → CDN 加速开关**打开后，服务端按「CDN 真实 IP 头」列表从前往后
匹配第一个合法 IP：

```
CF-Connecting-IP, True-Client-IP, Ali-CDN-Real-IP, X-Real-IP, X-Forwarded-For
```

- 头列表可在面板里增删/排序；只接受字母、数字、连字符，拒绝 `Authorization`/`Cookie` 等。
- 仍只在对端为 loopback/RFC1918 时采信，直连公网伪造头无效。
- `X-Forwarded-For` 仍取最后一跳，所以有 CDN 专用头时优先用专用头。
- 配置即时生效，无需重启。

**Rocket Loader 注意**（Cloudflare「Speed → 优化」里的自动脚本加速）：它会把页面里的
`<script>` 改写成延迟执行，主题的明暗模式脚本若被推迟到首绘之后，刷新时会先按相反
颜色绘制、稍后才翻转。服务端发出的主题 JS 与面板自定义 JS 标签已带 `data-cfasync="false"`
豁免改写；若在「自定义 head」里自己贴 `<script>`，需要首绘前生效的也请自行加这个属性，
或者直接在 Cloudflare 关掉 Rocket Loader。

Nginx 侧建议显式覆盖，避免客户端伪造透传：

```nginx
proxy_set_header CF-Connecting-IP $http_cf_connecting_ip;
proxy_set_header True-Client-IP $http_true_client_ip;
proxy_set_header Ali-CDN-Real-IP $http_ali_cdn_real_ip;
```

> 只有确认 Nginx/CDN 会覆盖这些头时才开启开关；若站点直接暴露 8080，
> 客户端可以自带同名头，不要启用。

## 四、从老站迁移

独立手册见 [migration.md](migration.md)（preflight → dry-run → import 三步 +
切流断言 + 签名钥对齐）。Docker 场景两个入口差异：

```bash
# 迁移 CLI 直接用镜像跑（不需要在服务器上装 Go）：
docker compose exec skin-nexus /app/skin-nexus migrate preflight \
  --env /data/legacy.env --textures /data/legacy-textures
# --textures 指向【老站】纹理目录（审计对象是老站的纹理树，不是新站数据卷）；
# legacy.env 与老站纹理目录可放进数据卷，或在 compose 临时加只读挂载：
#   - ./legacy.env:/data/legacy.env:ro
#   - /老站/storage/textures:/data/legacy-textures:ro
```

导入把老站的 options 全表原样搬过来，写法是「先到先得」（同键已存在就跳过，不覆盖）。因此老站若带着
`site_url` / `base_url`，它们会盖在你的 `SKIN_BASE_URL` 之上——迁移完成后到「管理 → 设置 → 站点地址」核对，
改成最终域名或直接留空回退 env，改完重启容器。细节与断言见 [migration.md](migration.md)。

## 五、备选：源码构建 + systemd（无 Docker 环境）

构建步骤见 [build.md](build.md) §二/§三；产物为单二进制 + `web/dist/` + `migrations/`。
systemd 单元完整示例：

```ini
[Unit]
Description=SkinNexus
After=network.target mysql.service

[Service]
WorkingDirectory=/opt/skin-nexus
Environment=SKIN_LISTEN=127.0.0.1:8080
Environment=SKIN_BASE_URL=https://skin.example.com
Environment=SKIN_DATABASE_DSN=skin:PASS@tcp(127.0.0.1:3306)/skin_nexus?parseTime=true&charset=utf8mb4
Environment=SKIN_DATA_DIR=/opt/skin-nexus/data
Environment=SKIN_MIGRATIONS_DIR=/opt/skin-nexus/migrations
Environment=SKIN_AUTO_MIGRATE=true
Environment=SKIN_ADMIN_TOKEN=<openssl rand -hex 32>
ExecStart=/opt/skin-nexus/skin-nexus
Restart=always

[Install]
WantedBy=multi-user.target
```

要点：工作目录须能读到 `web/dist` 与 `migrations/`（或用 `SKIN_MIGRATIONS_DIR` 指定）；
手动建表按序执行 `migrations/<引擎>/0001…` 直到目录里最后一个文件（以 `ls migrations/<引擎>` 实际输出为准），或设 `SKIN_AUTO_MIGRATE=true` 让启动时自动应用。
Nginx 反代与 §三完全相同。日志 `journalctl -u skin-nexus -f`。

## 六、运维周期检查

- **弱哈希看板**：管理面板仪表盘 `weakHashUsers` 归零前保持关注（用户登录即惰性换 argon2id）
- **部署自检**：管理面板「运行状态 → 部署自检」七项（站点地址 / 迁移水位 / 邮件 / 邮件域名解析 / 预览渲染 / 前端资源 / 插件签名密钥），改完配置点「重新检查」即可，不用重启也不用翻日志；无 Cookie 机器接法 `GET /api/admin/v1/diagnostics`（带 `X-Admin-Token`，不发送 `skin_session`）
- **测试发信**：同页「邮件服务」一行有「发送测试邮件」，收件人恒为**当前管理员账号自己的邮箱**（端点没有收件人字段，不做中继），失败会直接把 SMTP 的拒绝原因报出来并写进审计。只在网页会话下可用，`X-Admin-Token` 会被拒；未配置 SMTP 时明确回答「站点未配置邮件服务」而不是静默
- **Union 开关**：管理面板「站点设置」热切换——关 = 全 union 路由 404 + 纹理签名回本地密钥；开 = 即时恢复。开启前须已有成员密钥；面板展示信任声明（Union 模式下纹理签名私钥全网共享）
- **主题/外观**：主题包放 `skin-data` 卷的 `themes/`（规范见 [theme-spec.md](theme-spec.md)）；自定义 CSS/JS 与 SEO 在管理面板对应区块
- **定期**：备份任务跑 §2.6 两条命令；证书到期前续期；`docker compose pull` 后看 CHANGELOG 再升级

### 6.1 base 镜像与依赖的更新节奏

这套东西将来是交给「下一个接手的人」的，所以更新规则写成清单，不靠谁临时想起来。

| 层 | 当前值 | 支持窗口 | 谁负责升 |
|---|---|---|---|
| 运行时 | `alpine:3.24` | Alpine 分支约 2 年（3.24 至 2028-06） | 维护者，分支到期前换 tag 提 PR |
| Go 构建器 | `golang:1.27-alpine` | 1.27.x 补丁随 Go 发布 | 浮动 tag + CI `pull: true`，重建即最新补丁 |
| Node 构建器 | `node:22-alpine` | Node 22 LTS | 同上 |
| 数据库 | `mysql:8.0`（内置模式） | Oracle 维护窗口 | 站长自选；外部库（MySQL / MariaDB / PostgreSQL）与 SQLite 文件库同理，见 §2.2 |

**为什么构建层浮动、运行层钉死**：构建层不进镜像，重构建一次就是补丁——`docker/build-push-action`
里显式开了 `pull: true`，否则 buildx 缓存会拿旧 base，「重建即补丁」就不成立了。运行层是玩家实际拿到的
那层，钉在受支持分支上才能追溯；具体构建版本不用猜，管理面板「运行状态」直接报 `goVersion` 与 `mysqlVersion`。

**每季度一次（15 分钟）**：

```bash
docker build --pull -t skin-nexus:audit .        # 用最新 base 重建一次，看是否报错
docker run --rm skin-nexus:audit --version       # 版本号
# 面板「运行状态」核对 goVersion / mysqlVersion / migration，再看「部署自检」七项是否全绿
```

再对照上游：Go 的 release notes、Alpine 安全公告、`cd web && npm audit --audit-level=high`
（CI 将 high 与 critical 设为阻塞，low 及以上另写 step summary；修复高风险告警时仍应避免夹带无关大版本升级）。

**依赖更新已自动化**：`.github/dependabot.yml` 每周一（Asia/Shanghai）检查四类更新并开 PR——
go.mod（`server/`）、npm（`web/`）、Dockerfile 的 `FROM` 行、GitHub Actions。minor/patch 合并成每个
生态一条 PR，major 单独开（所以 vue-i18n 9→11 这种大版本会自己冒出来，不会淹没在小更新里）。
PR 走的是同一套 CI，覆盖率地板与结构闸都在拦。

一个覆盖不到的地方：`docker-compose.yml` 里的 `mysql:8.0` **不在** dependabot 的 docker 生态范围内
（它只读 Dockerfile），数据库镜像仍要按上面的季度自检手动核。
