<script setup>
// SkinNexus · Copyright (C) 2026 SkinNexus contributors · AGPL-3.0
import { ref, computed, watch, onMounted, onBeforeUnmount, defineAsyncComponent, provide } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, gateWatch } from './api.js'
import { transportError } from './errors.js'
import PageLoading from './components/PageLoading.vue'
import ToastHub from './components/ToastHub.vue'
import ModalHost from './components/ModalHost.vue'
import ReauthDialog from './components/ReauthDialog.vue'
import PluginSlot from './components/plugin/PluginSlot.vue'
import PluginFields from './components/plugin/PluginFields.vue'
// Route-level chunks: the login card must not download the admin tables,
// Markdown pipeline or skinview3d-adjacent pages on a 3 Mbps link.
const asyncPage = (loader) => defineAsyncComponent({
  loader, loadingComponent: PageLoading, delay: 120,
})
const AdminPanel = asyncPage(() => import('./components/AdminPanel.vue'))
const DevicePage = asyncPage(() => import('./pages/DevicePage.vue'))
const AuthorizedAppsPage = asyncPage(() => import('./pages/AuthorizedAppsPage.vue'))
const NotificationsPage = asyncPage(() => import('./pages/NotificationsPage.vue'))
const MyReportsPage = asyncPage(() => import('./pages/MyReportsPage.vue'))
const UnionBindPage = asyncPage(() => import('./pages/UnionBindPage.vue'))
const ServersPage = asyncPage(() => import('./pages/ServersPage.vue'))
const SetupPage = asyncPage(() => import('./pages/SetupPage.vue'))
const DashboardPage = asyncPage(() => import('./pages/DashboardPage.vue'))
const ClosetPage = asyncPage(() => import('./pages/ClosetPage.vue'))
const SkinlibPage = asyncPage(() => import('./pages/SkinlibPage.vue'))
const PlayersPage = asyncPage(() => import('./pages/PlayersPage.vue'))
const ProfilePage = asyncPage(() => import('./pages/ProfilePage.vue'))
const UploadPage = asyncPage(() => import('./pages/UploadPage.vue'))
const AccessPage = asyncPage(() => import('./pages/AccessPage.vue'))
const HelpPage = asyncPage(() => import('./pages/HelpPage.vue'))
const PhotoPage = asyncPage(() => import('./pages/PhotoPage.vue'))
const PluginPage = asyncPage(() => import('./components/plugin/PluginPage.vue'))
import { loadPluginUI, navPages, pageByPath, pluginLabel } from './pluginUI.js'
import { useSiteConfig } from './composables/useSiteConfig.js'
import { useSession } from './composables/useSession.js'
import { useGoto } from './composables/useGoto.js'
import { viewURLs, legacyRoutes } from './routes.js'
import { buildRooms, roomOf } from './roomNav.js'
import LoginCard from './components/auth/LoginCard.vue'
import RegisterCard from './components/auth/RegisterCard.vue'
import ForgotCard from './components/auth/ForgotCard.vue'
import ResetCard from './components/auth/ResetCard.vue'
import VerifyCard from './components/auth/VerifyCard.vue'
import TopBar from './components/shell/TopBar.vue'
import RoomNav from './components/shell/RoomNav.vue'
import RoomDock from './components/shell/RoomDock.vue'
import SiteFooter from './components/shell/SiteFooter.vue'
import { setLocale } from './i18n.js'
import { clearLegacyAdminToken, setUnauthorizedHandler } from './session.js'

const { t, locale } = useI18n()
// Site capabilities live in one composable so the auth cards and the shell read
// the same fetch result; App provides the ref to the tree under `siteConfig`.
const {
  siteConf, confLoaded, normalizeFooter,
  siteFooter, siteName, inviteFieldShown, inviteIsRequired,
  mailEnabled, verifyGateEnabled, emailFieldShown, unionEnabled, oidcEnabled, serverAccessEnabled, groupPhotoOn,
} = useSiteConfig()

// Session state and the two sign-in guards live with the auth flow; App keeps
// the refs it renders and provides them to the tree under the frozen keys
// `sessionUser` and `authState`.
const {
  user, isAdmin, authErr, authBusy, locked, lockSecondsLeft, waitText, startWait,
  verifyPending, pendingBusy, pendingNote, pendingChangeOpen, pendingEmail,
  verifyMailTo, verifyMailBusy, verifyMailNote,
  readMe, refreshMe, setSessionUser, pendingResend, pendingSaveEmail, resendVerificationMail, onInboxRead,
} = useSession()

// Which view the shell is on, and every transition into another one. The URL
// half stays below (viewURLs / legacyRoutes / the watches), because the source
// gates read the address-bar contract out of this file.
const {
  view, extPath, pendingExt, pendingView, menuOpen,
  openExt, finishAuth, authWaitingElsewhere, loginThen, skinlibLogin, goHome, backToDashboard,
} = useGoto({ isAdmin, user })

// Frozen injection keys (W4-1): sessionUser, siteConfig, gotoView — and
// authState, which arrives with the auth-card components. These names are the
// shell's public API to every page and plugin frame; renaming one is a
// breaking change for code that lives outside this file, so each is declared
// here once and never repeated as a literal elsewhere.
provide('sessionUser', user)
// login | register | setup | device | dashboard | closet | players |
// profile | apps | union | admin
// Host-rendered plugin fields on the register card (ui.forms "auth.register").
const pluginFormData = ref({})


// State the SHELL owns because a route or another card writes it: the forgot
// card's sent-state (the login link clears it), and the reset token the mail
// brought in on the URL. Every field a card types into lives in that card.
const forgotSent = ref(false)
const resetToken = ref('')
// 邮箱验证 (2026-11-02): /email-verify?token=… 由邮件带入。落地只展示按钮、
// 点击才消费：邮件网关与微信/QQ 内置浏览器会预取链接，进页面即兑换会把
// 一次性令牌烧在玩家点击之前。
const verifyToken = ref('')
const verifyState = ref('')      // '' | 'ready' | 'working' | 'done' | 'invalid' | 'mailed'
// Public site capabilities (GET /api/v1/site-config): the auth forms follow
// the deployment's real configuration — invite field required-or-absent,
// email field + forgot flow available-or-hidden. Until the fetch resolves
// (or if it fails) the pre-config UI stays = today's behavior.
// Pages read the deployment's real limits off the same boot fetch instead of
// hardcoding them (the upload form states the byte ceiling it will enforce).
provide('siteConfig', siteConf)
// Pages hand the player to another page (an empty closet points at the players
// page) through the shell, instead of a full reload that drops the boot state.
provide('gotoView', (v) => { view.value = v })
// Boot gate: hide the auth/shell until session + site capabilities settle.
// Without it a logged-in refresh renders the login card first (the old boot
// awaited setup→config→pluginUI→me sequentially, so the flash lasted seconds
// behind a high-latency CDN).
const booting = ref(true)
const bootErr = ref('')

// 我的后台的八间屋子（模型在 roomNav.js）。插件页按清单里的权限过滤后排在「接入」后面。
const rooms = computed(() => {
  const perm = Number((user.value && user.value.permission) || 0)
  return buildRooms({
    user: user.value,
    isAdmin: isAdmin.value,
    oidc: oidcEnabled.value,
    union: unionEnabled.value,
    servers: serverAccessEnabled.value,
    plugins: navPages('user')
      .filter((p) => perm >= Number(p.perm || 0))
      .map((p) => ({ path: p.path, label: pluginLabel(p.plugin, 'nav.' + p.id, p.nav.label) })),
  })
})
const inRoom = computed(() => !!roomOf(view.value, extPath.value))
// 维护中的非管理员、还没验证邮箱的账号只看得到一张卡片，标题导航和底栏都不给。
const shut = computed(() => !!(siteConf.value.maintenance && siteConf.value.maintenance.enabled && !isAdmin.value) || !!verifyPending.value)
// 以读和填为主的页面收窄；左边线和其它页一样，切换时不横移。
const slimPage = computed(() => ['profile', 'apps', 'notifications', 'myreports', 'access', 'union', 'help'].includes(view.value))

// 顶栏「我的后台」。没登录时先去登录页，地址换成干净的 /login：上一次带来的 ?next=
// 不该把这一次点击带去别处，登录完走 finishAuth 的默认落点，也就是更衣间。
// 不写 pendingView：注册卡用它判断「是不是有别的流程在等着接手」。
function goMine() {
  menuOpen.value = false
  if (user.value) { view.value = 'dashboard'; return }
  pendingView.value = ''
  pendingExt.value = ''
  if (location.pathname !== '/login' || location.search) history.pushState({ view: 'login' }, '', '/login')
  view.value = 'login'
}

// Brand mark: the N plate (favicon.svg same artwork, brand colors) — the
// topbar/auth-scene signature. Logo colors are brand assets: never retheme.
const brandSVG = '<svg viewBox="0 0 512 512" xmlns="http://www.w3.org/2000/svg">'
  + '<defs><linearGradient id="bn-g" x1="0" y1="0" x2="1" y2="1">'
  + '<stop offset="0" stop-color="#2f66ff"/><stop offset="0.55" stop-color="#2a8fe0"/><stop offset="1" stop-color="#20b983"/>'
  + '</linearGradient></defs>'
  + '<rect x="36" y="36" width="440" height="440" rx="96" fill="#f4f8ff" stroke="#d3def8" stroke-width="2"/>'
  + '<path d="M150 372V150h52l108 138V150h52v222h-52L202 234v138z" fill="url(#bn-g)"/>'
  + '</svg>'


// ── URL ↔ 视图双向同步（2026-10-27 逻辑修复：地址栏与视图曾完全脱节，
//    同一皮肤库两个 URL 并存）──
// 两张映射表在 routes.js（数据），这里只有同步行为：/skinlib 是皮肤库
// 唯一规范地址，/user/skinlib 仅作 PCL/旧链接深链兼容。
let syncingURL = false
watch(view, (v) => {
  menuOpen.value = false
  window.scrollTo?.(0, 0)
  let u = viewURLs[v]
  // The panel owns the segment below /admin (tab / plugin page). Entering the
  // panel surface must not clobber a deep link like /admin/users back to /admin
  // before AdminPanel mounts and reads it.
  if (v === 'admin' && (location.pathname === '/admin' || location.pathname.startsWith('/admin/'))) u = location.pathname
  if (u && location.pathname !== u && !syncingURL) history.pushState({ view: v }, '', u)
})
// Union is a hot module: if it is disabled while the bind page is open,
// leave the now-hidden page instead of showing a dead surface.
watch(unionEnabled, (on) => {
  if (!on && view.value === 'union') view.value = 'dashboard'
})
function onPopState() {
  syncingURL = true
  if (location.pathname.startsWith('/ext/')) {
    if (user.value) openExt(location.pathname)
    else { pendingExt.value = location.pathname; view.value = 'login' }
  } else if (location.pathname === '/email-verify') {
    view.value = 'verify'
    prepareEmailVerify()
  } else if (location.pathname === '/admin' || location.pathname.startsWith('/admin/')) {
    // AdminPanel's own popstate listener resolves the tab; here we only make
    // sure the shell is on the panel surface (or the login card when signed out).
    if (user.value) view.value = 'admin'
    else { pendingView.value = 'admin'; view.value = 'login' }
  } else {
    const v = legacyRoutes[location.pathname]
    if (v) view.value = v
    // 「我的后台」会往历史里写 /login，前进后退要认得它。
    else if (location.pathname === '/login' || location.pathname === '/register') {
      view.value = user.value ? 'dashboard' : location.pathname.slice(1)
    }
    else if (location.pathname === '/') view.value = user.value ? 'dashboard' : 'login'
  }
  syncingURL = false
}

// Session loss invalidates /me work first, then drops every shell-owned route
// and verification transient. Admin/tenant views unmount with `user`; the
// tenant composable also clears its own loaded data when its transport sees 401.
function clearSessionState({ keepURL = false } = {}) {
  setSessionUser(null)
  extPath.value = ''
  pendingExt.value = ''
  pendingView.value = ''
  menuOpen.value = false
  pendingBusy.value = false
  pendingNote.value = ''
  pendingChangeOpen.value = false
  pendingEmail.value = ''
  verifyToken.value = ''
  verifyState.value = ''
  verifyMailTo.value = ''
  verifyMailBusy.value = false
  verifyMailNote.value = ''
  authErr.value = ''
  authBusy.value = false
  forgotSent.value = false
  resetToken.value = ''
  pluginFormData.value = {}
  bootErr.value = ''
  syncingURL = true
  view.value = 'login'
  if (!keepURL) history.replaceState(null, '', '/')
  syncingURL = false
}
// The address survives in two cases. During boot a 401 only means "nobody is
// signed in": applyInitialRoute has not read the deep link yet, and wiping it
// here dropped every shared link on the way to the login card. And a panel URL
// is its own resume target (see finishAuth), so an operator whose session
// expired mid-review signs in and is back on the same application.
const unregisterUnauthorized = setUnauthorizedHandler(() => clearSessionState({
  keepURL: booting.value || location.pathname.startsWith('/admin/'),
}))

// Launcher deep links (blessing route parity): PCL derives the skin-management
// and profile pages by swapping the API root's yggdrasil path for
// `user/closet` / `user/profile` (PageLoginProfileSkin.xaml.cs:151,
// ProfileUi.cs:291) — the SPA must honor those URLs or the launcher's "换皮肤 /
// 修改密码" buttons land on the dashboard. Same for HMCL's yggdrasil convention.

function withBootTimeout(promise, ms) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      // Translated like every other transport failure: this one used to put
      // the bare word "timeout" inside the boot error sentence.
      reject(new Error(transportError('networkTimeout')))
    }, ms)
    promise.then((v) => { clearTimeout(timer); resolve(v) },
      (e) => { clearTimeout(timer); reject(e) })
  })
}

function applyInitialRoute() {
  const isDevice = location.pathname === '/device'
  if (location.pathname.startsWith('/ext/')) {
    if (user.value) openExt(location.pathname)
    else { pendingExt.value = location.pathname; view.value = 'login' }
  }
  else if (isDevice) view.value = 'device'
  // A1 找回密码: /reset-password?token=… comes back from the mail as a real
  // URL; /forgot-password is the shareable form of the login-card link.
  else if (location.pathname === '/reset-password') {
    resetToken.value = new URLSearchParams(location.search).get('token') || ''
    view.value = 'reset'
  }
  else if (location.pathname === '/forgot-password') view.value = 'forgot'
  // 邮箱验证: 落地只读 URL 展示按钮，预取不会烧掉一次性令牌（见 doEmailVerify）。
  else if (location.pathname === '/email-verify') {
    view.value = 'verify'
    prepareEmailVerify()
  }
  else if (!user.value && location.pathname === '/login') view.value = 'login'
  else if (!user.value && location.pathname === '/register') view.value = 'register'
  else if (location.pathname === '/admin' || location.pathname.startsWith('/admin/')) {
    // Panel deep link: logged in → straight to the panel (AdminPanel resolves
    // the tab/plugin from the URL); logged out → login card, resume after auth.
    if (user.value) view.value = 'admin'
    else pendingView.value = 'admin'
  }
  // 旧链接 /user/dashboard#upload：上传已经搬到自己的一页
  else if (location.pathname === '/user/dashboard' && location.hash === '#upload') {
    if (user.value) view.value = 'upload'
    else pendingView.value = 'upload'
  }
  else if (legacyRoutes[location.pathname]) {
    // launcher deep link: logged in → straight there; logged out → login card,
    // resume into the target view after authentication. /skinlib, /help
    // and /photo are public: an anonymous visitor must be able to read them, not be bounced
    // into a login wall (help exists precisely for people stuck outside).
    if (user.value) view.value = legacyRoutes[location.pathname]
    else if (['/skinlib', '/help', '/photo'].includes(location.pathname)) view.value = legacyRoutes[location.pathname]
    else pendingView.value = legacyRoutes[location.pathname]
  }
  else view.value = user.value ? 'dashboard' : 'login'
}

// A gate that closes mid-session must not leave a page full of buttons that
// 403: the transport reports the code, the shell re-reads its own state.
gateWatch.onVerifyRequired = refreshMe

async function boot() {
  booting.value = true
  bootErr.value = ''
  clearLegacyAdminToken()
  // One parallel round trip instead of four sequential ones: the login card
  // must not wait for setup→config→pluginUI before `me` even starts.
  const [setupR, confR, , meR] = await Promise.allSettled([
    withBootTimeout(fetch('/api/v1/setup/status').then((r) => r.json()), 8000),
    withBootTimeout(api.siteConfig(), 8000),
    loadPluginUI(),
    withBootTimeout(refreshMe({ propagateErrors: true }), 10000),
  ])
  if (setupR.status === 'fulfilled' && setupR.value && setupR.value.needs_setup) {
    view.value = 'setup'
    booting.value = false
    return
  }
  if (confR.status === 'fulfilled') {
    const conf = confR.value || {}
    siteConf.value = { ...siteConf.value, ...conf, footer: normalizeFooter(conf.footer) }
    confLoaded.value = true
  }
  // refreshMe commits through setSessionUser, or clears and notifies on 401.
  // Network/5xx/timeout preserve any good session and show a retryable error.
  if (meR.status === 'rejected' && !(meR.reason && meR.reason.status === 401)) {
    bootErr.value = (meR.reason && meR.reason.message) || 'network error'
    booting.value = false
    return
  }
  applyInitialRoute()
  booting.value = false
}


// 邮箱验证 (2026-11-02): the link is single-use. Landing only reads the URL;
// the POST happens on click, because mail gateways and in-app browsers prefetch
// links and would spend the token before the player arrives. The server never
// says which check failed (unknown / expired / already used), so the UI has one
// failure state and it says exactly that.
function prepareEmailVerify() {
  verifyToken.value = new URLSearchParams(location.search).get('token') || ''
  verifyState.value = verifyToken.value ? 'ready' : 'invalid'
}

async function doEmailVerify() {
  if (verifyState.value === 'working' || verifyState.value === 'done') return
  if (!verifyToken.value) { verifyState.value = 'invalid'; return }
  verifyState.value = 'working'
  try {
    await api.confirmEmailVerification(verifyToken.value)
    verifyState.value = 'done'
    // The gate reads user.verifyRequired from the last /me. Without this the
    // "done" card's button leads back into the pending block it just cleared.
    if (user.value) await refreshMe()
  } catch (e) {
    verifyState.value = 'invalid'
  }
}

// The four sign-in cards share one state (only one is ever on screen), so it
// is provided as one object instead of four prop chains. This is the fourth
// frozen injection key; the cards inject it and never reach into this file.
provide('authState', {
  user, busy: authBusy, err: authErr, locked, waitText, startWait,
  finishAuth, authWaitingElsewhere, setSessionUser, refreshMe,
  siteConf, confLoaded, mailEnabled, verifyGateEnabled, emailFieldShown,
  inviteFieldShown, inviteIsRequired,
  forgotSent, resetToken,
  verifyState, verifyMailTo, verifyMailBusy, verifyMailNote, verifyPending,
  prepareEmailVerify, doEmailVerify, resendVerificationMail,
  pluginFormData,
})

// Resend from the gated-signup landing. Same endpoint and same wording as the
// profile page's button; the server's own rate window answers, and its code
// arrives already run through the error dictionary.
// The three things a pending account may still do. Each one re-reads /me,
// because the verdict is the server's: after a resend, an address change or a
// successful exchange, the shell has to stop treating the player as blocked
// without a reload.
function onSettingsChanged(key, value) {
  if (key === 'serveraccess_enabled') {
    siteConf.value = { ...siteConf.value, serveraccess_enabled: value === '1' }
  }
}
async function doLogout() {
  try {
    await api.logout()
  } catch { /* session may already be gone — still sign out locally */ }
  clearSessionState()
}

onBeforeUnmount(() => unregisterUnauthorized())

onMounted(() => {
  boot()
  window.addEventListener('popstate', onPopState)
  window.addEventListener('keydown', (e) => { if (e.key === 'Escape') menuOpen.value = false })
})
</script>

<template>
  <div v-if="booting" class="boot-screen" role="status" aria-live="polite">
    <span class="boot-logo" v-html="brandSVG"></span>
    <span class="spinner boot-spinner" aria-hidden="true"></span>
    <p class="muted">{{ t('common.loading') }}</p>
  </div>
  <div v-else-if="bootErr" class="boot-screen">
    <p class="error" role="alert">{{ t('common.dataLoadFailed', { message: bootErr }) }}</p>
    <button @click="boot">{{ t('common.retry') }}</button>
  </div>
  <div v-else class="app-shell">
    <a class="skip-link" href="#main-content">{{ t('common.skipToContent') }}</a>
    <!-- 顶栏：品牌区 + 语言 + 会话操作（sticky 玻璃带） -->
    <TopBar :view="view" :menu-open="menuOpen" :site-name="siteName"
            :brand-svg="brandSVG" :brand-logo="siteConf.brand_logo" :photo="groupPhotoOn" @toggle-menu="menuOpen = !menuOpen" @logout="doLogout" @mine="goMine" />

    <!-- 手动维护提示：管理员照常使用全站，但别忘了关掉维护（M1.2） -->
    <div v-if="isAdmin && siteConf.maintenance && siteConf.maintenance.enabled" class="maint-notice" role="status">
      <div class="maint-notice-inner">
        <span>{{ t('admin.maintenanceNotice') }}<template v-if="siteConf.maintenance.block_protocols">{{ t('admin.maintenanceNoticeProtocols') }}</template></span>
        <a href="/admin/settings">{{ t('admin.maintenanceNoticeLink') }}</a>
      </div>
    </div>

    <div id="main-content" class="container" tabindex="-1">
    <!-- AUTH VIEWS: 分栏场景式（左=远山+N 牌，右=表单）。独立 v-if：error 横幅
         不参与视图条件链 -->
    <template v-if="['login', 'register', 'forgot', 'reset', 'verify'].includes(view)">
      <div class="auth-split">
        <aside class="auth-scene" aria-hidden="true">
          <span class="brandmark" v-html="brandSVG"></span>
          <svg class="scene-mountains" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 600 320" preserveAspectRatio="none">
            <path class="mtn-far" d="M0,200 L80,168 170,192 260,140 350,178 440,132 520,170 600,150 V320 H0 Z"/>
            <path class="mtn-mid" d="M0,242 L110,212 230,238 340,198 450,234 540,204 600,226 V320 H0 Z"/>
            <path class="mtn-near" d="M0,282 L130,260 280,278 430,254 600,272 V320 H0 Z"/>
          </svg>
          <div class="scene-fog fog-a"></div>
          <div class="scene-fog fog-b"></div>
          <div class="scene-copy">
            <h1>{{ siteName }}</h1>
            <div class="scene-fact">{{ t('site.tagline') }}</div>
          </div>
        </aside>
        <div class="auth-pane">

    <!-- LOGIN -->
    <LoginCard v-if="view === 'login'" />
    <RegisterCard v-else-if="view === 'register'" />
    <ForgotCard v-else-if="view === 'forgot'" />
    <ResetCard v-else-if="view === 'reset'" />
    <VerifyCard v-else-if="view === 'verify'" />
          </div><!-- /auth-pane -->
      </div><!-- /auth-split -->
    </template>

    <!-- SETUP wizard (first run) -->
    <template v-else-if="view === 'setup'">
      <SetupPage />
    </template>

    <!-- DEVICE verification (launcher OAuth) -->
    <template v-else-if="view === 'device'">
      <div v-if="!user" class="card" style="max-width: 420px;">
        <h2>{{ t('device.needLogin') }}</h2>
        <div class="muted">{{ t('device.needLoginHint') }}</div>
        <button @click="view = 'login'">{{ t('device.goLogin') }}</button>
      </div>
      <template v-else>
        <DevicePage :oidc-enabled="oidcEnabled" />
        <div class="row" style="margin-top: 12px;">
          <button class="secondary" @click="backToDashboard">{{ t('nav.backToDashboard') }}</button>
        </div>
      </template>
    </template>

    <!-- public skin library: anonymous visitors browse without a session -->
    <template v-else-if="!user && view === 'skinlib'">
      <SkinlibPage :user="user" @login="skinlibLogin" />
    </template>

    <!-- help is public too — see applyInitialRoute -->
    <template v-else-if="!user && view === 'help'">
      <HelpPage />
    </template>

    <template v-else-if="!user && view === 'photo'">
      <PhotoPage @login="loginThen('photo')" />
    </template>

    <!-- 手动维护期间普通用户登录后只能看到这张卡片（页面本身由服务端的维护门
         挡在外面，这里只接住从 /login 登录进来的非管理员）。 -->
    <template v-else-if="user && siteConf.maintenance && siteConf.maintenance.enabled && !isAdmin">
      <div class="card" style="max-width: 480px;">
        <h2>{{ t('admin.maintenanceNotice') }}</h2>
        <p class="muted">{{ t('auth.maintenanceVisitor') }}</p>
        <button class="secondary" @click="doLogout">{{ t('common.logout') }}</button>
      </div>
    </template>

    <!-- The gate on the web side. Past the grace window an unverified account
         is not a member with a cookie — the server refuses everything that
         acts as this account — so the panel is replaced rather than annotated.
         Three ways out, all of them reachable: the link can be resent, the
         address can be corrected (a typo at signup is otherwise permanent),
         and the session can be ended. -->
    <template v-else-if="user && verifyPending">
      <div class="card verify-block">
        <h2>{{ t('auth.pendingTitle') }}</h2>
        <p class="muted" v-if="mailEnabled">{{ t('auth.pendingBody', { email: user.email || '' }) }}</p>
        <p class="error" role="alert" v-else>{{ t('auth.pendingNoMail') }}</p>
        <p class="muted" role="status" v-if="pendingNote">{{ pendingNote }}</p>
        <div class="row" style="margin-top: 16px; flex-wrap: wrap;">
          <button v-if="mailEnabled" :disabled="pendingBusy" @click="pendingResend">{{ t('auth.pendingResend') }}</button>
          <button class="secondary" @click="pendingChangeOpen = !pendingChangeOpen">{{ t('auth.pendingChange') }}</button>
          <button class="secondary" @click="doLogout">{{ t('common.logout') }}</button>
        </div>
        <div class="row" style="margin-top: 12px; flex-wrap: wrap;" v-if="pendingChangeOpen">
          <label class="fld" for="f-pending-email">{{ t('auth.pendingNewEmail') }}
            <input id="f-pending-email" v-model="pendingEmail" type="email" autocomplete="email" @keyup.enter="pendingSaveEmail" />
          </label>
          <button :disabled="pendingBusy" @click="pendingSaveEmail">{{ t('common.save') }}</button>
        </div>
      </div>
    </template>

    <!-- 登录后的外壳：标题导航 + 页面。皮肤库和帮助不属于后台，不带标题导航。 -->
    <template v-else-if="user">
      <div class="user-shell">
        <RoomNav v-if="inRoom" :view="view" :ext-path="extPath" :rooms="rooms" @open-ext="openExt" />
        <main class="user-main" :class="{ slim: slimPage }">
          <DashboardPage v-if="view === 'dashboard'" :read-me="readMe" />
          <SkinlibPage v-else-if="view === 'skinlib'" :user="user" @login="skinlibLogin" />
          <PhotoPage v-else-if="view === 'photo'" @login="loginThen('photo')" />
          <ClosetPage v-else-if="view === 'closet'" />
          <PlayersPage v-else-if="view === 'players'" />
          <UploadPage v-else-if="view === 'upload'" />
          <AccessPage v-else-if="view === 'access'" :oidc-enabled="oidcEnabled" />
          <ProfilePage v-else-if="view === 'profile'" :mail-enabled="mailEnabled" :read-me="readMe" />
          <NotificationsPage v-else-if="view === 'notifications'" @read="onInboxRead" />
          <MyReportsPage v-else-if="view === 'myreports'" />
          <AuthorizedAppsPage v-else-if="view === 'apps'" :oidc-enabled="oidcEnabled" />
          <HelpPage v-else-if="view === 'help'" />
          <UnionBindPage v-else-if="view === 'union'" />
          <ServersPage v-else-if="view === 'servers'" :enabled="serverAccessEnabled" />
          <PluginPage v-else-if="view === 'ext'" :path="extPath" />
          <AdminPanel v-else-if="view === 'admin'" :user="user" :site-conf="siteConf" :conf-loaded="confLoaded" @settings-changed="onSettingsChanged" />
        </main>
      </div>
    </template>
    </div><!-- /container -->
    <SiteFooter :site-footer="siteFooter" />
    <RoomDock v-if="user && inRoom && !shut" :view="view" :ext-path="extPath" :rooms="rooms" />
  </div><!-- /app-shell -->
  <ToastHub />
  <ModalHost />
  <ReauthDialog />
</template>

<style scoped>
/* v3: shell 全局样式统一在 style.css（topbar/auth-split/侧栏图标/用户卡），
   scoped 不再重复定义 —— 主题包按全局类覆盖。 */
.boot-screen {
  min-height: 100dvh;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 14px;
  padding: 24px;
  text-align: center;
  background: var(--bg, #101825);
  color: var(--text, #e9edf1);
}
.boot-logo { width: 56px; height: 56px; display: block; }
.boot-logo :deep(svg) { width: 100%; height: 100%; }
.boot-spinner { width: 22px; height: 22px; }
</style>
