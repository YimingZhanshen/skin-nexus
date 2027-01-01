<div align="center">

# SkinNexus / 肤枢

[中文](README.zh.md)

<img src="docs/assets/logo.svg" width="140" alt="SkinNexus pixel hub N mark">

> The self-hosted skin site, Yggdrasil external login and player management for Minecraft: players sign in once in the launcher and join straight away, skins and capes follow the login, and identities, skins and administration stay in your hands.

[![CI](https://github.com/YimingZhanshen/skin-nexus/actions/workflows/ci.yml/badge.svg)](https://github.com/YimingZhanshen/skin-nexus/actions/workflows/ci.yml) [![release](https://img.shields.io/badge/release-v0.7.0-blue)](https://github.com/YimingZhanshen/skin-nexus/releases/tag/v0.7.0) [![license](https://img.shields.io/badge/license-AGPL--3.0-green)](LICENSE)

[What it is](#what-it-is) · [Why SkinNexus](#why-skinnexus) · [Quick start](#quick-start) · [Features](#features) · [Docs site](https://docs.skin.yimingzhanshen.cn/) · [License](#contributing-and-license)

</div>

---

<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/hero-join-flow.png">
    <img src="docs/assets/hero-join-flow.gif" width="1000" alt="Animation: the launcher screen shows the account already signed in, Join is pressed, and the player enters the server with no password typed">
  </picture>
</p>

## What it is

Offline-mode community servers have an identity problem: the server cannot tell who is who. The usual workaround is an in-game password lock such as AuthMe, where players type `/login <password>` after every join, while skins are left to separate mods. Skin sites solve part of this, but a bare blessing-skin-server (bs) only hosts skins — launcher sign-in via Yggdrasil, or device-code login via OIDC, has to be assembled from plugins.

SkinNexus is a self-hosted skin site that ships that missing half built in: a Yggdrasil-compatible external-login endpoint (authlib-injector contract), optional OIDC device-code login, a player-facing site for skins, capes and wardrobes, and an admin console for players, bans and content. Players sign in once in a compatible launcher and join without retyping a password; skins and capes load with the login. **Who it is for:** owners of offline-mode community servers and skin-site admins — especially those running bs plus Yggdrasil plugins — teams migrating off blessing-skin-server, small servers that want a low-cost footprint (Docker Compose or SQLite), and, secondarily, launcher, plugin and theme authors. One Go binary plus a Vue 3 front end, AGPL-3.0, current release v0.7.0.

## Why SkinNexus

Many community servers today run bs together with a Yggdrasil/OIDC plugin or a game-side password plugin. SkinNexus starts from that combination and turns it into one system with one data model and one upgrade path.

| Area | blessing-skin-server (bs) as commonly deployed | SkinNexus |
|---|---|---|
| External login (passwordless) | Skin site on its own; Yggdrasil or OIDC login comes from separate plugins | Yggdrasil endpoint built in (authlib-injector contract); OIDC device-code login built in and enabled with one setting |
| Lossless migration into SkinNexus | — | `migrate preflight → dry-run → import` keeps accounts, players, UUIDs, legacy password hashes and texture files; the old site is read-only and rollback is restoring the target backup (see [minimal example](#minimal-example-moving-from-blessing-skin-server)) |
| Account-level bans | Website-side ban; refusing the player on join needs the Yggdrasil plugin or a game-side lock | Banning an account revokes its site sessions, launcher tokens, OIDC tokens and join sessions, and the Yggdrasil login/join path refuses it; renaming a player does not change its UUID, so it does not lift the ban |
| Reported-texture moderation | Report takedown skips the reference-count guard and leaves no tombstone (snapshot 2026-11-01) | Reference count first (players, closets, avatars); a still-referenced texture is hidden rather than deleted, and deletions leave a tombstone |
| Search visibility | Content pages are a Twig shell with limited server-side rendering (snapshot 2026-11-01) | SSR home and texture detail pages, sitemap, robots.txt, llms.txt, and optional IndexNow submissions with a retry ledger (off by default) |
| Deployment and operations | PHP/Laravel + MySQL stack to run and upgrade | One Go binary + Vue 3; MySQL, MariaDB, PostgreSQL or SQLite; official GHCR image and one Compose file; deployment self-check in the panel; unified operations CLI |
| Extensions | Large plugin ecosystem; the plugin directory has no signature chain (snapshot 2026-11-01) | Ed25519-signed plugin market and theme market; build-free theme packs; plugin host with guards and durable jobs |

Other projects in this space make different trade-offs: Drasl (Go) is strong on engineering discipline and mounts the full non-authlib-injector surface, including `/publickeys` and the certificates family; Armorial (formerly HRPAuth) has the deepest MFA stack (TOTP, WebAuthn, email second factor, recovery keys) but has split Yggdrasil and the skin service out of its repository; the new AsterYggdrasil (Rust) is systematic about object storage, full-text search and release engineering; chrly focuses on signed texture delivery for the Ely.by ecosystem; element-skin is broad in features; PigeonSkin occupies search results with a Cloudflare-based free-service approach. The bs column reflects [docs/competitor-analysis.md](docs/competitor-analysis.md) — a per-cell, source-referenced comparison. bs-column facts come from the 2026-11-01 snapshot (coverage re-checked 2026-11-09, status corrections and additions 2026-11-15); competitor columns and the SkinNexus column are the 2026-12-31 snapshot (AsterYggdrasil `0ce44d3d`, Armorial `5f91b80`, Drasl `6557318`, etc.) — and competitors keep changing; see the [competitor analysis](https://docs.skin.yimingzhanshen.cn/competitor-analysis) for evidence and method.

The same discipline is visible in the repository itself: six real-database integration legs in CI (MySQL 8.0/5.7, MariaDB 11.4/10.11, PostgreSQL 16, SQLite), an AST gate that keeps error codes in a closed catalogue, and `scripts/check-docs.mjs`, which checks documented environment variables and quick-start keys against the code. On a 2-core / 3.5 GB VPS, the recorded run served about 600 RPS for the landing page, 5,182 RPS for texture delivery and 2,365 RPS for Yggdrasil metadata with zero errors — a small-machine measurement, not a capacity promise (see [docs/CHANGELOG.md](docs/CHANGELOG.md)). If you just want to see it run, [Quick start](#quick-start) stands up a fresh site and never touches an existing bs installation; moving data over is a separate, read-only-for-the-old-site step.

## Features

- **Players** — upload skins and capes by drag-and-drop with a 3D preview, build a wardrobe, browse the skin library, report and favourite; TOTP two-factor authentication with backup codes, passkeys (WebAuthn; opt-in in the panel, and only on HTTPS or localhost), a login-device list, email verification, password reset and optional CAPTCHA on the public forms. The web UI ships in English and Simplified Chinese.
- **Owners and moderators** — manage players and content; account-level bans that revoke sessions and launcher tokens; invite codes, announcements, an admin audit trail and theming with theme packs; reference-counted moderation with tombstones; a panel self-check (site, migrations, mail and DNS, verification gate, preview rendering, assets, signing keyring), a downloadable redacted diagnostics bundle, and consistent SQLite snapshots/backups.
- **Game servers and launchers** — built-in Yggdrasil endpoint whose legacy `/api/yggdrasil/**` wire contract is kept compatible with existing launchers, optional OIDC device-code login, Mojang sessionserver fallback for premium profiles (on by default), MUA Union interoperability, an optional per-server access module, and an official launcher API plugin.
- **Extensions and discoverability** — Ed25519-signed plugin market (goja host, guards, durable jobs) and theme market, build-free theme packs, SSR home and detail pages with sitemap, robots.txt and llms.txt, and event-driven IndexNow submissions with a retry ledger when enabled.
- **Operators** — the same binary is an operations CLI (`doctor`, `fsck`, `maintenance`, `backup`, `set-password`, `disable-2fa`, `disable-captcha`, `clear-custom-code`, `redetect-models`, `verify-proxy`, `migrate`, `version`); argon2id password hashing with lazy rehashing of 12 legacy bs/AuthMe schemes; sessions and launcher tokens stored as SHA-256 digests; optional Prometheus `/metrics` endpoint (off by default).

<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-diag-check.png">
    <img src="docs/assets/card-diag-check.gif" width="286" alt="Animation: the admin panel re-runs its deployment self-check; eight items settle into normal, warning and failing badges, and a test mail is sent from the failing row">
  </picture>
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-refcount-block.png">
    <img src="docs/assets/card-refcount-block.gif" width="286" alt="Animation: deleting a reported texture is refused because players, closets and avatars still reference it, so the admin hides it and the evidence stays">
  </picture>
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-upload-skin.png">
    <img src="docs/assets/card-upload-skin.gif" width="286" alt="Animation: a PNG is dragged onto the drop zone, a local preview and upload progress appear, and it lands as the first row of the texture list">
  </picture>
</p>

Full feature tour: [docs site](https://docs.skin.yimingzhanshen.cn/). Under the hood: one Go binary + Vue 3, with MySQL / MariaDB / PostgreSQL / SQLite.

### V4 UI and interaction

- **Four skies and zero-shift navigation**: ships with Day, Dusk, Rain and Clear Night sky palettes and rounded frosted surfaces resolved before first paint, sharing tokens and header across SSR pages and the SPA. The fixed header and dashboard tab bar keep 0px layout shift from 360px to 1920px, paired with a five-slot mobile bottom dock (≤760px).
- **Dressing room and wardrobe**: `/user/dashboard` pairs a 3D player preview on the left with your wardrobe on the right — click a skin or cape to equip and save immediately, with automatic rollback on failure and one-click undo back to the previous outfit. The wardrobe uses a static thumbnail grid (auto-selecting when you have one player), while upload lives at `/user/upload` and launcher setup at `/user/access`.
- **Skin library, split detail page and outer-layer thumbnails**: a compact, frameless skin library grid with front-cropped cape thumbnails, plus a split detail view with a 3D stage (poses, outer-layer toggle, auto-rotate, public cape try-on, off-screen pause and WebGL loss recovery). Server-rendered thumbnails now include jacket, sleeve and trouser outer layers (64×32 legacy skins unchanged, `RenderVersion` 6).
- **Group photo (`/photo`, off by default)**: pick a scene, place up to three players or skins, undo or remove, and export PNG with automatic framing. Controlled by `group_photo_enabled`, `group_photo_scenes` or theme `photo_scenes`. An optional campus scene pack lives in [`examples/themes/wzbc-campus/`](examples/themes/wzbc-campus/) without altering site colours; core ships with no campus assets.
- **Live sky sync for plugin iframes**: switching skies pushes a `theme` `postMessage` payload with `sky` so embedded plugin pages recolour live without reloading (see [`examples/plugins/hello-ui/`](examples/plugins/hello-ui/)).

#### Group photo and four skies preview

The scenes below come from the optional [`examples/themes/wzbc-campus/`](examples/themes/wzbc-campus/) pack (`/photo` is disabled by default; installing it adds photo spots, landing-page backdrops and a topbar logo without changing site colours, and all four skies stay available).

<table>
  <tr><th width="50%">Day</th><th width="50%">Dusk</th></tr>
  <tr>
    <td><img src="examples/themes/wzbc-campus/field-day.webp" alt="South Campus Field in daylight"></td>
    <td><img src="examples/themes/wzbc-campus/field-dusk.webp" alt="South Campus Field at dusk"></td>
  </tr>
  <tr><th>Clear Night</th><th>Rain</th></tr>
  <tr>
    <td><img src="examples/themes/wzbc-campus/field-night.webp" alt="South Campus Field on a clear night"></td>
    <td><img src="examples/themes/wzbc-campus/field-rain.webp" alt="South Campus Field in the rain"></td>
  </tr>
</table>
## Quick start

You need Docker Engine with the Compose v2 plugin (`pull_policy` and the quick-start file require Compose v2), `openssl` to generate secrets, and a browser. The image is published on GHCR as `ghcr.io/yimingzhanshen/skin-nexus:latest` (public, so no `docker login` is needed); no source checkout is required — the commands below download only the Compose file and write `.env`, and they never touch an existing blessing-skin-server.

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

Open `http://<host>:8080/setup`. On an empty database the first run of the install wizard creates the super admin and closes the site's setup gate; because the form is reachable before anyone exists, it asks for the `SKIN_SETUP_TOKEN` you set above. Fill in the site name, the admin account (nickname, email, password), the skin domains and the setup token. The wizard is a one-way door: once completed, the setup endpoint answers 404 forever. If `SKIN_SETUP_TOKEN` is left empty, the server generates a random token on each boot while the site is still uninitialised and prints it in the startup log; a wrong token returns HTTP 403.

Upgrades keep the data volumes (`skin-data`, `skin-db`) in place and only replace the container:

```bash
docker compose -f docker-compose.quickstart.yml pull && docker compose -f docker-compose.quickstart.yml up -d
```

Schema migrations only move forward, so rollback means running the previous image tag (`SKIN_IMAGE_TAG`) against the backup you took first — see the [deploy docs](https://docs.skin.yimingzhanshen.cn/deploy) before upgrading.

Two things before going live:

1. **Reverse proxy** — forward `X-Forwarded-Proto` and `X-Forwarded-For` (copy the Nginx config from the [deploy docs](https://docs.skin.yimingzhanshen.cn/deploy)). Without them, scheme detection, per-IP registration limits and login rate limiting all see the proxy's address instead of the player's. `SKIN_TRUSTED_PROXIES` controls which peers may claim `X-Forwarded-For` (empty trusts loopback and private ranges). Do not expose port 8080 directly to the public internet.
2. **Back up the signing key** — copy `/data/sign-key.pem` out of the `skin-data` volume (and `oidc-key.pem` if you enable OIDC). It is generated on first boot; lose it and every skin profile players have downloaded fails signature verification. Whole-volume backup commands are in the deploy docs.

More options — external databases (MySQL 5.7/8.0, MariaDB 10.11/11.4, PostgreSQL 14+, SQLite), bare-metal/systemd, reverse proxy, backups, troubleshooting — live at [docs.skin.yimingzhanshen.cn/deploy](https://docs.skin.yimingzhanshen.cn/deploy). Coming from blessing-skin-server? See the [migration guide](https://docs.skin.yimingzhanshen.cn/migration): check first, rehearse, then switch, with a rollback path.

## Minimal example: moving from blessing-skin-server

Migration is a separate step after the new site is running, and it is operator-driven: check first, rehearse, then import. `migrate preflight` is read-only and does not connect to any database; `migrate import --dry-run` writes nothing; the real import queries the old database and reads/copies the old texture tree, leaving the old site untouched. The repository ships a fully fabricated fixture under [`demo/legacy`](demo/README.md) (3 users, 3 players, 4 textures, 4 UUID mappings, 2 invite codes; passwords are `demo1234`) so you can run the whole flow before touching real data:

```bash
cd server

# 1. Preflight: read the old .env password schemes and audit the texture tree
go run ./cmd/skin-nexus migrate preflight \
  --env ../demo/legacy/.env --textures ../demo/legacy/textures

# 2. Dry run: read the old fixture and report what would be imported; writes nothing
go run ./cmd/skin-nexus migrate import \
  --source-dsn sqlite:$(pwd)/../demo/legacy/legacy.db \
  --target-dsn sqlite:/path/to/skin-nexus.db \
  --source-prefix legacy_ \
  --textures-src ../demo/legacy/textures \
  --textures-dst /path/to/skin-nexus-textures \
  --dry-run

# 3. Real import: run the same command without --dry-run
#    (back up the target database and texture directory first)
```

The target paths above are placeholders; the target site must have been started once with `SKIN_AUTO_MIGRATE=true` so its schema exists. On the fixture, the measured result (2026-11-15, SQLite on both ends, from [`demo/README.md`](demo/README.md)) is:

- preflight reports the texture tree 4/4 clean (`hashMismatch=0`, `badIHDR=0`) and the bcrypt chain aligned;
- dry-run reports users 3 / players 3 / textures 4 / uuid_map 4 / options 2 / closet 3 / invite codes 2;
- import inserts every row with zero skipped and prints `uuid clean: in=4 orphans=1 out=3` — the orphan `GhostDemo` mapping is dropped by the UUID cleaner;
- after import, starting the server with `SKIN_LEGACY_ENV` pointing at the fixture `.env` lets `alice@example.com` (super admin), `bob@example.com` and `carol@example.com` sign in with `demo1234`. The old password hashes keep verifying without a reset (lazily rehashed to argon2id on web login). In the measured Yggdrasil `authenticate` call, alice's old password returned HTTP 200 with profile `AliceDemo` and UUID `aaaa1111…` unchanged.

For real data, follow the full runbook in [`docs/migration.md`](docs/migration.md): variant pre-checks for forked bs schemas, target backup, `SKIN_LEGACY_ENV` for sites with non-bcrypt/argon2 hashes, reconciliation assertions and rollback. Files whose name is not the content hash (`HASH-MISMATCH`) are refused rather than silently copied, and preflight lists them before you commit. Docker deployments run the same commands inside the container, e.g. `docker compose exec skin-nexus /app/skin-nexus migrate preflight …` with in-container paths.

## Off-campus invite applications

The club site or a trusted backend can submit off-campus invite requests without SMTP or email verification. Full API contract: [`docs/invite-applications.md`](docs/invite-applications.md).

- **Isolated submit and lookup**: internal callers submit via HMAC-SHA256-signed `POST /internal/v1/invite-applications`; applicants check status with a browser-generated random token via `POST /api/v1/invite-applications/receipt` (pending for 7 days, visible for 48 hours after decision, hidden immediately once redeemed).
- **Credentials and proxy restriction**: set `SKIN_INVITE_KEY_ID` (1–32 lowercase alphanumeric or hyphen characters) and `SKIN_INVITE_SECRET` (independent 32-byte lowercase hex secret, never reuse `SKIN_ADMIN_TOKEN`); **public reverse proxies must reject `/internal/`**.
- **Notifications and transactional audit**: every admin receives an in-site notification and reviews requests under **Admin → Invite Applications**. Approval or rejection commits atomically with an audit log entry (`invite_application_approve` / `invite_application_reject`), recording the rejection reason while keeping applicant name, email and invite code out of the audit log.
- **Migration**: added as `0041_invite_applications.sql` across MySQL / MariaDB, PostgreSQL and SQLite DDL trees.
## Configuration

The quick-start Compose file sets only what is required; everything else has a default. Its `.env` file carries the first five variables below; the last three are the most useful knobs to know about:

| Variable | Required / default (quick start) | Purpose |
|---|---|---|
| `SKIN_BASE_URL` | Required (e.g. `https://skin.example.com`) | Public site URL used for texture URLs, page links and the default OIDC issuer. Set the final address before the first start: changing it later leaves old and new texture URLs in use at the same time. |
| `SKIN_DB_PASSWORD` | Required | Password for the built-in MySQL `skin` user; substituted into `SKIN_DATABASE_DSN` and `MYSQL_PASSWORD`. |
| `SKIN_DB_ROOT_PASSWORD` | Required | Root password for the bundled `mysql:8.0` service only. |
| `SKIN_ADMIN_TOKEN` | Required by the quick-start Compose file | Machine/API fallback for admin endpoints (`X-Admin-Token`). The admin panel itself signs in with an admin account; in a self-maintained deployment an empty value turns the machine-token channel off. |
| `SKIN_SETUP_TOKEN` | Optional; empty → random token per boot, printed in the log | One-time token the `/setup` wizard asks for. It closes the window in which the first visitor to an empty site would become super admin; a wrong token returns HTTP 403; it is ignored once the site is initialised. |
| `SKIN_DATA_DIR` | `/data` in the quick-start Compose file (source default `./data`) | Data root: `textures/`, `themes/`, signing keys, `logs/`, `backups/`. |
| `SKIN_MOJANG_FALLBACK` | `1` (on) | Query Mojang's official sessionserver when `profile`/`hasJoined` misses locally. Set `0` to avoid outbound requests; the panel toggle `ygg_mojang_fallback` overrides it at runtime. |
| `SKIN_PORT` | `8080` (Compose-only, read by the Compose file) | Host port mapped to container port 8080. |

Once the site is running, panel-backed settings (site name, skin domains, SMTP, rate limits, federation parameters) are stored in the database and should be changed in the admin panel; the matching environment variable is only a first-boot default. Also remember that `.env` only interpolates the Compose file: a variable that is not listed under `environment:` there never reaches the container.

Full environment variable table, database options, reverse-proxy settings and backup procedures: [docs.skin.yimingzhanshen.cn/deploy](https://docs.skin.yimingzhanshen.cn/deploy) (repository copy: [`docs/deploy.md`](docs/deploy.md)).

## Boundaries and limitations

- **No object storage or CDN integration.** Textures are stored on local disk under `SKIN_DATA_DIR` (`/data` in the image). There is no S3/OSS/COS adapter and no CDN cache-invalidation API; the panel's CDN switch only changes how the client IP is detected behind a CDN. Back up the `skin-data` volume together with the database.
- **No `/publickeys` endpoint or certificate family.** Yggdrasil metadata advertises the texture-signing public key in authlib-injector style, and OIDC discovery is served at `/api/yggdrasil/.well-known/openid-configuration`; `minecraftservices/publickeys` answers 404, as it did on bs. External login targets authlib-injector-compatible launchers (and OIDC device-code launchers), not native clients pointed at `-Dminecraft.api.*.host`.
- **No Microsoft/Xbox Live sign-in or built-in premium-account binding.** Accounts are site accounts. Premium players are covered by the Mojang sessionserver fallback (`SKIN_MOJANG_FALLBACK`, on by default, which sends local misses to Mojang); there is no built-in code path that links a Mojang account to a site account.
- **Optional modules are off until you enable them.** OIDC device-code login (`SKIN_OIDC_ENABLED`), MUA Union, the per-server access module, IndexNow, CAPTCHA, passkeys, `/metrics` and third-party login providers each need an explicit enable step. Turning IndexNow on submits public site URLs to Microsoft Bing.
- **Upgrades move the schema forward only.** Migrations are not rolled back by the application: rolling back means running the previous image tag (`SKIN_IMAGE_TAG`) against the backup you took first. The release that rewrote sessions and launcher tokens as SHA-256 digests (0.6.x) is one-way — after it, a downgrade forces players to sign in again. Take a backup of the database and `skin-data` before every upgrade.
- **What CI covers and what it does not.** CI runs unit tests, race tests, a loopback Server Access E2E over a disposable SQLite file, the web tests/build/audit, and integration suites on MySQL 8.0/5.7, MariaDB 11.4/10.11, PostgreSQL 16 and SQLite. It does not start a real Minecraft client, authlib-injector or a browser; the Server Access E2E is not a substitute for acceptance with real clients or external databases (see [`docs/compat-matrix.md`](docs/compat-matrix.md)).
- **Documentation is Chinese-first.** The docs site, deployment/migration runbooks and handbook are written in Chinese. The two READMEs and the web UI (English / Simplified Chinese) are bilingual, but English coverage beyond the READMEs is thin.

## Project structure and development

```
server/        Go backend: cmd/skin-nexus (HTTP server + operations CLI), cmd/skin-plugin (package/sign CLI),
               internal/ (ygg, oidc, auth, texture, migrate, store, webapi, adminapi, plugin, seo, ...)
  migrations/  DDL trees for mysql/, sqlite/, postgres/
web/           Vue 3 + Vite front end (npm ci && npm run build → web/dist)
docs/          VitePress docs site and in-repo runbooks
demo/          Fabricated blessing-skin-server fixture for migration rehearsals
scripts/       Repository gates (check-docs, check-locales, ...)
docker-compose.quickstart.yml, docker-compose.yml, Dockerfile
```

Toolchain: Go 1.26.0 (`server/go.mod`), Node 22.x for the docs site (`docs/package.json` `engines`; CI uses Node 22 for web and docs), Docker for images. The shortest local loop:

```bash
# Backend: build, vet, test
cd server && go build ./... && go vet ./... && go test ./...

# Backend integration tests (needs a reachable test database)
SKIN_TEST_DSN='user:pass@tcp(127.0.0.1:3306)/skin_nexus_test?parseTime=true' \
  go test -tags integration ./internal/store/

# Frontend
cd web && npm ci && npm run build

# Docs site
cd docs && npm ci && npm run docs:build
```

CI (`.github/workflows/ci.yml`) adds race tests, the six-leg database matrix, the Server Access E2E, locale/error-code parity, a documentation job and Docker build checks. Build, CI and self-check details are in [`docs/build.md`](docs/build.md).

## Documentation

| I want to… | Go to |
|---|---|
| Deploy, environment variables, reverse proxy, backups | [docs.skin.yimingzhanshen.cn/deploy](https://docs.skin.yimingzhanshen.cn/deploy) |
| Migrate from blessing-skin-server | [docs.skin.yimingzhanshen.cn/migration](https://docs.skin.yimingzhanshen.cn/migration) · [`docs/migration.md`](docs/migration.md) |
| Integrate off-campus invite applications | [`docs/invite-applications.md`](docs/invite-applications.md) |
| Build from source, understand CI | [docs.skin.yimingzhanshen.cn/build](https://docs.skin.yimingzhanshen.cn/build) |
| Check protocol compatibility | [docs.skin.yimingzhanshen.cn/compat-matrix](https://docs.skin.yimingzhanshen.cn/compat-matrix) |
| Write a plugin or theme, or configure group-photo scenes | [plugin-spec](https://docs.skin.yimingzhanshen.cn/plugin-spec) · [theme-spec](https://docs.skin.yimingzhanshen.cn/theme-spec) · [`docs/theme-spec.md`](docs/theme-spec.md) |
| Publish and sign extensions | [docs.skin.yimingzhanshen.cn/plugin-publishing](https://docs.skin.yimingzhanshen.cn/plugin-publishing) |
| Integrate a launcher | [docs.skin.yimingzhanshen.cn/launcher-api](https://docs.skin.yimingzhanshen.cn/launcher-api) |
| Use the optional per-server access module | [`docs/server-access.md`](docs/server-access.md) |
| Read the competitor evidence and method | [docs.skin.yimingzhanshen.cn/competitor-analysis](https://docs.skin.yimingzhanshen.cn/competitor-analysis) |
| See what changed and when | [`docs/CHANGELOG.md`](docs/CHANGELOG.md) |
| Browse the knowledge handbook | [docs.skin.yimingzhanshen.cn/handbook](https://docs.skin.yimingzhanshen.cn/handbook/) |

Current release: v0.7.0. Latest change (2027-01-02): merged the V4 UI overhaul (four skies, zero-shift navigation, dressing room, skin library, group-photo scenes, plugin sky sync) and off-campus invite applications; full history in [docs/CHANGELOG.md](docs/CHANGELOG.md).

## Contributing and license

SkinNexus is licensed under AGPL-3.0 — see [`LICENSE`](LICENSE). `Copyright (c) 2026 YMZS (YimingZhanshen) and SkinNexus contributors`.

Contributions are welcome: translations (the UI is English / Simplified Chinese), theme packs, plugins, code and documentation. Open an issue or a pull request; branch model, commit format and PR requirements are in [`CONTRIBUTING.md`](CONTRIBUTING.md). Governance is BDFL and changes go through pull requests — see [`GOVERNANCE.md`](GOVERNANCE.md); participation is covered by [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md), and vulnerability reports and supported versions are in [`SECURITY.md`](SECURITY.md).
