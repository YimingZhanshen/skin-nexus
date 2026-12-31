<p align="center">
  <a href="README.zh.md">中文</a>
</p>

<p align="center">
  <img src="docs/assets/logo.svg" alt="SkinNexus" width="96" height="96">
</p>

<h1 align="center">SkinNexus / 肤枢</h1>

<p align="center">The WZBC MC club skin site and self-hosted Minecraft external-login server: sign in once in your launcher and join straight away, while skins, capes and player management stay in your hands.</p>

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
  <a href="#highlights">Highlights</a> ·
  <a href="#preview">Preview</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#off-campus-invite-applications">Invite Applications</a> ·
  <a href="#architecture-and-development">Architecture &amp; Dev</a> ·
  <a href="#documentation">Documentation</a> ·
  <a href="#boundaries-and-license">Boundaries &amp; License</a>
</p>

This repository ([WZBCMC/skin-nexus](https://github.com/WZBCMC/skin-nexus)) serves the WZBC MC club skin site directly and also works for self-hosted offline-mode community servers. Built on upstream [SkinNexus](https://github.com/YimingZhanshen/skin-nexus) as a single Go binary plus a Vue 3 front end, it ships Yggdrasil external login (authlib-injector contract), optional OIDC device-code login, skin and cape management, a wardrobe dressing room and an admin console.

## Highlights

### V4 UI and Interaction

- **Four skies and zero-shift navigation**: ships with Day, Dusk, Rain and Clear Night sky palettes and rounded frosted surfaces resolved before first paint, sharing tokens and header across SSR pages and the SPA. The fixed header and dashboard tab bar keep 0px layout shift from 360px to 1920px, paired with a five-slot mobile bottom dock (≤760px).
- **Dressing room and wardrobe**: `/user/dashboard` pairs a 3D player preview on the left with your wardrobe on the right — click a skin or cape to equip and save immediately, with automatic rollback on failure and one-click undo back to the previous outfit. The wardrobe uses a static thumbnail grid (auto-selecting when you have one player), while upload lives at `/user/upload` and launcher setup at `/user/access`.
- **Skin library, split detail page and outer-layer thumbnails**: a compact, frameless skin library grid with front-cropped cape thumbnails, plus a split detail view with a 3D stage (poses, outer-layer toggle, auto-rotate, public cape try-on, off-screen pause and WebGL loss recovery). Server-rendered thumbnails now include jacket, sleeve and trouser outer layers (64×32 legacy skins unchanged, `RenderVersion` 6).
- **Group photo (`/photo`, off by default)**: pick a scene, place up to three players or skins, undo or remove, and export PNG with automatic framing. Controlled by `group_photo_enabled`, `group_photo_scenes` or theme `photo_scenes`. An optional campus scene pack lives in [`examples/themes/wzbc-campus/`](examples/themes/wzbc-campus/) without altering site colours; core ships with no campus assets.
- **Live sky sync for plugin iframes**: switching skies pushes a `theme` `postMessage` payload with `sky` so embedded plugin pages recolour live without reloading (see [`examples/plugins/hello-ui/`](examples/plugins/hello-ui/)).

### External Login, Security and Operations

- **External login and account security**: built-in `/api/yggdrasil` endpoint, optional OIDC device-code login, Mojang sessionserver fallback for premium profiles (on by default), MUA Union interoperability and an optional per-server access module. Supports TOTP 2FA with backup codes, passkeys (WebAuthn, opt-in), active-device management, email verification, password reset and optional CAPTCHA. Account-level bans revoke web sessions, launcher tokens and OIDC tokens together, and renaming a player never changes its UUID.
- **Moderation, migration and ops CLI**: reported items check player, wardrobe and avatar references before deletion, hiding still-referenced entries with evidence preserved. The admin panel includes deployment self-checks, audit logs, redacted diagnostics bundles and consistent SQLite snapshots. The same binary runs the operations CLI (`doctor`, `fsck`, `maintenance`, `backup`, `set-password`, `disable-2fa`, `disable-captcha`, `clear-custom-code`, `redetect-models`, `verify-proxy`, `migrate`, `version`) and lossless migration from blessing-skin-server (`preflight → dry-run → import`, keeping accounts, players, UUIDs, 12 legacy password schemes and skin files).
- **Extensions and discoverability**: Ed25519-signed plugin market (goja host, guards, durable jobs) and build-free theme market; SSR landing and skin detail pages with sitemap, `robots.txt`, `llms.txt` and optional IndexNow submissions.

## Preview

<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/hero-join-flow.png">
    <img src="docs/assets/hero-join-flow.gif" width="960" alt="Launcher shows signed-in account, Join is clicked, and the player enters the server without typing a password">
  </picture>
</p>

### Core Workflows

<table>
  <tr>
    <th width="33%">Drag-and-Drop Skin Upload</th>
    <th width="34%">Panel Deployment Self-Check</th>
    <th width="33%">Reference-Counted Moderation</th>
  </tr>
  <tr>
    <td>
      <picture>
        <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-upload-skin.png">
        <img src="docs/assets/card-upload-skin.gif" alt="Drag a PNG skin onto the drop zone, preview and upload progress appear, and it lands at the top of the list">
      </picture>
    </td>
    <td>
      <picture>
        <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-diag-check.png">
        <img src="docs/assets/card-diag-check.gif" alt="Admin panel re-runs its deployment self-check and sends a test mail from a failing row">
      </picture>
    </td>
    <td>
      <picture>
        <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/card-refcount-block.png">
        <img src="docs/assets/card-refcount-block.gif" alt="Deleting a reported skin still referenced by players or wardrobes is refused, so the admin hides it and preserves evidence">
      </picture>
    </td>
  </tr>
</table>

### Group Photo and Four Skies (Optional `wzbc-campus` Theme Pack)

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

## Quick Start

Requires Docker Engine with Compose v2 and `openssl` to generate secrets. The commands below pull the public upstream image `ghcr.io/yimingzhanshen/skin-nexus:latest` (no `docker login` needed) without touching any existing site; to deploy the latest changes from this repository, build from source as shown in [Architecture and Development](#architecture-and-development).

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

Open `http://<host>:8080/setup` to run the one-time setup wizard (super admin, site name, skin domains); once completed, `/setup` answers 404 permanently. If `SKIN_SETUP_TOKEN` is left empty, a random token is printed on each boot while uninitialised. Always back up the database and `skin-data` volume before upgrading:

```bash
docker compose -f docker-compose.quickstart.yml pull && docker compose -f docker-compose.quickstart.yml up -d
```

### Key Environment Variables

| Variable | Quick-start requirement / default | Purpose |
| --- | --- | --- |
| `SKIN_BASE_URL` | Required | Public site URL used for skin URLs, page links and default OIDC issuer; set final address before first boot |
| `SKIN_DB_PASSWORD` | Required | Password for the bundled MySQL `skin` user |
| `SKIN_DB_ROOT_PASSWORD` | Required | Root password for the bundled MySQL container |
| `SKIN_ADMIN_TOKEN` | Required in quick start | Machine/API fallback (`X-Admin-Token`); empty disables the machine-token channel |
| `SKIN_SETUP_TOKEN` | Optional | One-time token for `/setup` to prevent unauthorised first-boot claim |
| `SKIN_DATA_DIR` | `/data` (source default `./data`) | Data root: skin and cape files, themes, signing keys, logs and backups |
| `SKIN_MOJANG_FALLBACK` | `1` (on) | Query Mojang sessionserver on local misses; overridable in the panel |
| `SKIN_PORT` | `8080` (Compose only) | Host port mapped to container port 8080 |

Two checks before going live:

1. **Reverse proxy**: forward `X-Forwarded-Proto` and `X-Forwarded-For` (configure `SKIN_TRUSTED_PROXIES`), **block public access to `/internal/`**, and do not expose port 8080 directly to the internet.
2. **Back up signing keys**: copy `/data/sign-key.pem` (and `oidc-key.pem` if OIDC is enabled) along with `skin-data` and the database.

### Migrating from blessing-skin-server

A fabricated fixture is included under [`demo/legacy`](demo/README.md) (3 accounts, 3 players, 4 skins, 2 invite codes; password `demo1234`) so you can rehearse read-only before touching real data. Full runbook: [`docs/migration.md`](docs/migration.md).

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

## Off-Campus Invite Applications

The club site or a trusted backend can submit off-campus invite requests without SMTP or email verification. Full API contract: [`docs/invite-applications.md`](docs/invite-applications.md).

- **Isolated submit and lookup**: internal callers submit via HMAC-SHA256-signed `POST /internal/v1/invite-applications`; applicants check status with a browser-generated random token via `POST /api/v1/invite-applications/receipt` (pending for 7 days, visible for 48 hours after decision, hidden immediately once redeemed).
- **Credentials and proxy restriction**: set `SKIN_INVITE_KEY_ID` (1–32 lowercase alphanumeric or hyphen characters) and `SKIN_INVITE_SECRET` (independent 32-byte lowercase hex secret, never reuse `SKIN_ADMIN_TOKEN`); **public reverse proxies must reject `/internal/`**.
- **Notifications and transactional audit**: every admin receives an in-site notification and reviews requests under **Admin → Invite Applications**. Approval or rejection commits atomically with an audit log entry (`invite_application_approve` / `invite_application_reject`), recording the rejection reason while keeping applicant name, email and invite code out of the audit log.
- **Migration**: added as `0041_invite_applications.sql` across MySQL / MariaDB, PostgreSQL and SQLite DDL trees.

## Architecture and Development

### Repository Layout

| Path | Purpose |
| --- | --- |
| [server/](server/) | Go backend: `cmd/skin-nexus` (server + ops CLI), `cmd/skin-plugin` (packaging/signing CLI), `internal/` packages and `migrations/` DDL trees |
| [web/](web/) | Vue 3 + Vite front end (`npm run build` outputs to `web/dist`) |
| [docs/](docs/) | VitePress documentation site and in-repo runbooks |
| [examples/](examples/) | Sample plugins (including `hello-ui` sky-sync example) and the `themes/wzbc-campus/` picture pack (photo scenes, landing backdrops, logo) |
| [demo/](demo/) | Fabricated blessing-skin-server fixture for migration rehearsals |
| [scripts/](scripts/) | Repository gates for docs, locales, sky contrast, accessibility and theme contract |
| [docker-compose.quickstart.yml](docker-compose.quickstart.yml) | Zero-edit quick-start Compose file (see also [docker-compose.yml](docker-compose.yml)) |

### Common Dev and Verification Commands

Toolchain: Go 1.26 and Node.js 22.

```bash
# Backend build, vet and unit tests
cd server && go build ./... && go vet ./... && go test ./...

# Frontend install, tests and build
cd web && npm ci && npm test && npm run build

# Repository consistency and docs gates (from repo root)
node scripts/check-docs.mjs
node scripts/check-locales.mjs
node scripts/check-sky-contrast.mjs
node scripts/check-a11y.mjs

# Docs site build
cd docs && npm ci && npm run docs:build
```

For database integration tests against a reachable test instance:

```bash
cd server && SKIN_TEST_DSN='user:pass@tcp(127.0.0.1:3306)/skin_nexus_test?parseTime=true' \
  go test -tags integration ./internal/store/
```

## Documentation

| I want to… | Go to |
| --- | --- |
| Deploy, full env var table, reverse proxy and backups | [`docs/deploy.md`](docs/deploy.md) · [Docs site](https://docs.skin.yimingzhanshen.cn/deploy) |
| Migrate from blessing-skin-server | [`docs/migration.md`](docs/migration.md) · [`demo/README.md`](demo/README.md) |
| Integrate off-campus invite applications | [`docs/invite-applications.md`](docs/invite-applications.md) |
| Build from source and understand CI | [`docs/build.md`](docs/build.md) |
| Check protocol compatibility and competitor evidence | [`docs/compat-matrix.md`](docs/compat-matrix.md) · [`docs/competitor-analysis.md`](docs/competitor-analysis.md) |
| Author, sign and publish plugins | [`docs/plugin-spec.md`](docs/plugin-spec.md) · [`docs/plugin-publishing.md`](docs/plugin-publishing.md) |
| Build theme packs and group-photo scenes | [`docs/theme-spec.md`](docs/theme-spec.md) |
| Integrate launchers and per-server access | [`docs/launcher-api.md`](docs/launcher-api.md) · [`docs/server-access.md`](docs/server-access.md) |
| Read release and change history | [`docs/CHANGELOG.md`](docs/CHANGELOG.md) |

Current version: v0.7.0. Latest update: shipped V4 Phase 1 & 2 UI overhaul (four sky presets, zero-shift nav & mobile dock, dressing room, wardrobe & skin library, outer-layer thumbnails, group photo, plugin iframe sky sync) plus off-campus invite applications with transactional audit logging; full history in [`docs/CHANGELOG.md`](docs/CHANGELOG.md).

## Boundaries and License

### Boundaries

- **Local disk storage**: skins, capes and site files live under `SKIN_DATA_DIR`; there is no S3/OSS/COS adapter or CDN purge API, so back up `skin-data` together with the database.
- **Auth scope**: built for authlib-injector and OIDC device-code launchers; `/publickeys` and certificate endpoints are not implemented, and Microsoft/premium account binding is not built in (premium profiles rely on Mojang sessionserver fallback).
- **Optional modules are off by default**: group photo (`/photo`), OIDC, MUA Union, per-server access, passkeys, CAPTCHA, IndexNow and `/metrics` each require explicit opt-in.
- **Forward-only schema migrations**: rollbacks restore a prior backup with the previous image tag.

### Attribution, License and Notices

- **Upstream project**: built on [YimingZhanshen/skin-nexus](https://github.com/YimingZhanshen/skin-nexus), `Copyright (c) 2026 YMZS (YimingZhanshen) and SkinNexus contributors`.
- **Club maintenance**: maintained at [WZBCMC/skin-nexus](https://github.com/WZBCMC/skin-nexus). Report issues on [GitHub Issues](https://github.com/WZBCMC/skin-nexus/issues); never post personal details, invite codes or application lookup links publicly.
- **License**: source code is licensed under [AGPL-3.0](LICENSE). See [`CONTRIBUTING.md`](CONTRIBUTING.md), [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md), [`GOVERNANCE.md`](GOVERNANCE.md) and [`SECURITY.md`](SECURITY.md).
- **Disclaimer**: WZBC MC campus scene assets are for non-commercial club display and are not officially endorsed by the university. Not an official Minecraft product; not approved by or associated with Mojang or Microsoft.
