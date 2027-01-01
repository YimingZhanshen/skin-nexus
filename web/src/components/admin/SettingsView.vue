<script setup>
// SettingsView: the 站点设置 group — env-migrated site knobs + OAuth
// clients + SEO + appearance/themes (moved out of the old card flow in B1;
// semantics unchanged: bool normalization, refetch-on-error, one-click SEO).
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { fetchJSON } from '../../adminApi.js'
import { confirmDialog } from '../../dialog.js'
import { formatWhen } from '../../format.js'
import CaptchaWidget from '../CaptchaWidget.vue'
import ThemeMarketSection from './ThemeMarketSection.vue'
import SeoSection from './SeoSection.vue'
import OidcClientsCard from './OidcClientsCard.vue'

// t() and nothing else renders these, so the sentences must stay legal message
// templates: check-locales rule 7 rejects a bare @ or | in settings.*.desc,
// which is what took the whole settings screen down (the compiler threw).
const { t, locale } = useI18n()
const emit = defineEmits(['settings-changed'])

// Settings panel: env-migrated site knobs
const settings = ref([])
const setError = ref('')
const setOk = ref('')
let settingsSeq = 0
let appearanceSeq = 0
let appearanceActionSeq = 0
let disposed = false

// row widget routing (shared by loadSettings normalization + template)
const boolKeys = new Set([
  'invite_required', 'require_verification', 'indexnow_enabled',
  'union_enabled', 'union_enable_update', 'union_enable_oauth2', 'union_resolve_names',
  'serveraccess_enabled',
  'ygg_mojang_fallback', 'cdn_enabled',
  'maintenance_enabled', 'maintenance_block_protocols',
  'captcha_recaptcha_invisible', 'passkey_enabled', 'group_photo_enabled',
])
const textKeys = new Set([
  'skin_domains', 'announcement', 'custom_player_name_regexp', 'texture_name_regexp',
  'union_oauth2_sig_public_key', 'cdn_headers', 'maintenance_message', 'group_photo_scenes',
])

// Panel section grouping: the backend tags every whitelist key with a
// `group`; this list is the display order (unknown ids fall to the end,
// keeping the API forward-compatible). Order: everyday knobs first, protocol
// bridges next, one-off actions last.
const GROUP_ORDER = ['basic', 'register', 'captcha', 'mail', 'texture', 'photo', 'security', 'logs', 'ygg', 'maintenance', 'oidc', 'serveraccess', 'union', 'indexnow']
const unionOn = computed(() => String(settings.value.find((s) => s.key === 'union_enabled')?.value || '0') === '1')
// When Union is off, hide its configuration pages but keep the master switch
// under its own heading so it reads as "Union 联盟 → 模块总开关", not an
// orphaned row in an unrelated section.
const visibleSettings = computed(() => settings.value.filter((s) =>
  unionOn.value || s.key === 'union_enabled' || !s.key.startsWith('union_')
))
const groupedSettings = computed(() => {
  const buckets = new Map()
  for (const s of visibleSettings.value) {
    const g = s.group || 'other'
    if (!buckets.has(g)) buckets.set(g, [])
    buckets.get(g).push(s)
  }
  const ordered = GROUP_ORDER.filter((g) => buckets.has(g))
    .map((g) => ({ id: g, items: buckets.get(g) }))
  for (const [g, items] of buckets) {
    if (!GROUP_ORDER.includes(g)) ordered.push({ id: g, items })
  }
  return ordered
})
// i18n title with a readable fallback for unknown/missing group ids
const groupTitle = (g) => {
  const key = `admin.settingsGroup.${g}`
  const title = t(key)
  return title === key ? g : title
}
// A setting row is a short title (settings.<key>.label) over a full sentence
// (settings.<key>.desc). The API only carries descKey; the label key follows
// the same convention and falls back to the sentence for older payloads.
const settingLabel = (s) => {
  const key = `settings.${s.key}.label`
  const title = t(key)
  return title === key ? t(s.descKey) : title
}
// Narrow screens collapse the description under a "?" toggle instead of
// stuffing title and sentence into one paragraph row.
const descOpen = ref(new Set())
function toggleDesc(key) {
  const next = new Set(descOpen.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  descOpen.value = next
}

async function loadSettings() {
  if (disposed) return
  const mine = ++settingsSeq
  setError.value = ''
  try {
    const d = await fetchJSON('/api/admin/v1/settings')
    if (mine !== settingsSeq) return
    // Bool rows normalize to "1"/"0" on load (review B P2: the checkbox uses
    // true-value="1", so a stored "true"/"on"/"yes" rendered as UNCHECKED and
    // the next save silently wrote the feature back to "0").
    settings.value = (d.settings || []).map((s) =>
      boolKeys.has(s.key)
        ? { ...s, value: ['1', 'true', 'on', 'yes'].includes(String(s.value).toLowerCase()) ? '1' : '0' }
        : s
    )
  } catch (e) { if (mine === settingsSeq) setError.value = e.message }
}

async function saveSetting(s) {
  setError.value = ''
  setOk.value = ''
  try {
    await fetchJSON('/api/admin/v1/settings', {
      method: 'PUT', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ key: s.key, value: s.value }),
    })
    setOk.value = t('common.saved')
    emit('settings-changed', s.key, s.value)
    await loadSettings()
    if (s.key === 'indexnow_enabled' && indexnowOn.value) await loadIndexNowSubs()
  } catch (e) {
    // review P2-10: refetch so the UI doesn't keep a toggled-but-unsaved value
    await loadSettings()
    // Multi-line text is work: put it back so the line named in the error can be fixed.
    const row = textKeys.has(s.key) && settings.value.find((x) => x.key === s.key)
    if (row) row.value = s.value
    setError.value = e.message
  }
}

// A secret never comes back from the server, so an untouched field means
// "leave it as it is" — the backend says so, and `set` is the only thing the
// operator can see. Clearing is its own explicit action.
function secretHint(s) {
  if (!s.secret) return s.default || ''
  return s.set ? t('admin.settingsSecretSet') : t('admin.settingsSecretUnset')
}
async function clearSetting(s) {
  if (!(await confirmDialog(t('admin.settingsClearConfirm', { key: s.key }), { danger: true }))) return
  setError.value = ''
  try {
    await fetchJSON('/api/admin/v1/settings', {
      method: 'PUT', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ key: s.key, clear: true }),
    })
    setOk.value = t('common.saved')
    emit('settings-changed', s.key, '')
    await loadSettings()
  } catch (e) {
    await loadSettings()
    setError.value = e.message
  }
}

// SEO (phase 3)
// Appearance + themes
const appearance = ref(null)
const appearError = ref('')
const appearOk = ref('')
const themes = ref([])
async function loadAppearance() {
  if (disposed) return
  const mine = ++appearanceSeq
  appearError.value = ''
  try {
    const data = await fetchJSON('/api/admin/v1/appearance')
    if (mine !== appearanceSeq) return
    if (!Array.isArray(data.footer_links)) data.footer_links = []
    if (typeof data.footer_text !== 'string') data.footer_text = ''
    appearance.value = data
    const th = await fetchJSON('/api/admin/v1/themes')
    if (mine === appearanceSeq) themes.value = th.themes || []
  } catch (e) { if (mine === appearanceSeq) appearError.value = e.message }
}
async function appearSave() {
  if (disposed) return
  const mine = ++appearanceActionSeq
  // The save owns the next canonical snapshot; an older appearance/themes
  // loader may no longer publish over the draft or its post-save refresh.
  appearanceSeq++
  appearError.value = ''
  appearOk.value = ''
  try {
    await fetchJSON('/api/admin/v1/appearance', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(appearance.value),
    })
    if (disposed || mine !== appearanceActionSeq) return
    appearOk.value = t('common.saved')
    await loadAppearance()
  } catch (e) {
    if (disposed || mine !== appearanceActionSeq) return
    // review P2-10: refetch so the UI doesn't keep unsaved values
    await loadAppearance()
    if (disposed || mine !== appearanceActionSeq) return
    appearError.value = e.message
  }
}

// OIDC clients

// IndexNow manual push: one click submits every current public page. The
// button only exists while the switch is on — with the feature off the
// endpoint would just answer 409, so the panel does not offer it.
const indexnowOn = computed(() =>
  String(settings.value.find((s) => s.key === 'indexnow_enabled')?.value || '0') === '1')
const indexnowBusy = ref(false)
const indexnowMsg = ref('')
const indexnowErr = ref('')
// Submit ledger (M7): counts, the newest ten rows and the retry-failed action
// live next to the manual push so both read as one IndexNow section.
const indexnowSubs = ref([])
const indexnowCounts = ref({ ok: 0, pending: 0, failed: 0 })
const indexnowSubsErr = ref('')
const indexnowRetryBusy = ref(false)
const indexnowRetryMsg = ref('')
const indexnowStatusText = (s) => {
  if (s === 'ok') return t('admin.settings.indexnowStatusOk')
  if (s === 'failed') return t('admin.settings.indexnowStatusFailed')
  return t('admin.settings.indexnowStatusPending')
}
async function loadIndexNowSubs() {
  if (disposed) return
  indexnowSubsErr.value = ''
  try {
    const d = await fetchJSON('/api/admin/v1/indexnow/submissions?page=1&pageSize=10')
    if (disposed) return
    indexnowSubs.value = d.submissions || []
    indexnowCounts.value = d.counts || { ok: 0, pending: 0, failed: 0 }
  } catch (e) {
    if (!disposed) indexnowSubsErr.value = e.message
  }
}
async function indexnowPush() {
  if (disposed || indexnowBusy.value) return
  indexnowBusy.value = true
  indexnowMsg.value = ''
  indexnowErr.value = ''
  try {
    // 5000 detail pages at 1000 per batch can outlast the default 20s budget.
    const d = await fetchJSON('/api/admin/v1/indexnow/push', { method: 'POST' }, 60000)
    if (disposed) return
    if (d.failedBatches > 0) {
      indexnowMsg.value = d.firstFailStatus
        ? t('admin.settings.indexnowPushPartial', { failed: d.failedBatches, batches: d.batches, status: d.firstFailStatus })
        : t('admin.settings.indexnowPushNetworkFail', { failed: d.failedBatches, batches: d.batches })
    } else {
      indexnowMsg.value = t('admin.settings.indexnowPushDone', { urls: d.urls, batches: d.batches })
    }
    await loadIndexNowSubs()
  } catch (e) {
    if (!disposed) indexnowErr.value = e.message
  } finally {
    if (!disposed) indexnowBusy.value = false
  }
}
async function indexnowRetryFailed() {
  if (disposed || indexnowRetryBusy.value) return
  indexnowRetryBusy.value = true
  indexnowRetryMsg.value = ''
  indexnowErr.value = ''
  try {
    const d = await fetchJSON('/api/admin/v1/indexnow/retry-failed', { method: 'POST' })
    if (disposed) return
    indexnowRetryMsg.value = t('admin.settings.indexnowRetryDone', { n: d.requeued || 0 })
    await loadIndexNowSubs()
  } catch (e) {
    if (!disposed) indexnowErr.value = e.message
  } finally {
    if (!disposed) indexnowRetryBusy.value = false
  }
}

async function load() {
  // SEO and the OIDC clients fetch for themselves on mount — each owns its
  // own retry banner, so the settings screen does not serialize them.
  await loadSettings()
  await loadAppearance()
  if (indexnowOn.value) await loadIndexNowSubs()
}

// Captcha self-test (M4): the widget renders from the saved settings (a
// half-filled config reads as off on the server, so the button stays disabled
// here too) and the button sends one token through the server's own check.
const captchaCfg = computed(() => {
  const m = Object.fromEntries(settings.value.map((s) => [s.key, s]))
  const provider = String((m.captcha_provider && m.captcha_provider.value) || 'none')
  const siteKey = String((m.captcha_site_key && m.captcha_site_key.value) || '').trim()
  const secretSet = !!(m.captcha_secret_key && m.captcha_secret_key.set)
  const ready = ['turnstile', 'hcaptcha', 'recaptcha'].includes(provider) && siteKey !== '' && secretSet
  const invisible = provider === 'recaptcha' && String((m.captcha_recaptcha_invisible && m.captcha_recaptcha_invisible.value) || '0') === '1'
  return { provider, siteKey, invisible, ready }
})
const captchaTestRef = ref(null)
function setCaptchaTestRef(el) { captchaTestRef.value = el }
const captchaTesting = ref(false)
const captchaMsg = ref('')
const captchaErr = ref('')
async function captchaTest() {
  if (disposed || captchaTesting.value || !captchaCfg.value.ready) return
  captchaMsg.value = ''
  captchaErr.value = ''
  captchaTesting.value = true
  try {
    const token = (await (captchaTestRef.value ? captchaTestRef.value.getToken() : '')) || ''
    if (!token) {
      captchaErr.value = t('auth.captchaRequiredErr')
      return
    }
    const d = await fetchJSON('/api/admin/v1/captcha/test', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token }),
    })
    if (disposed) return
    if (d.ok) {
      captchaMsg.value = t('admin.settings.captchaTestOk', { hostname: d.hostname || '—' })
    } else {
      captchaMsg.value = t('admin.settings.captchaTestFailed', {
        category: d.category || '', code: d.provider_code || '—', hostname: d.hostname || '—',
      })
    }
  } catch (e) {
    if (!disposed) captchaErr.value = e.message
  } finally {
    captchaTesting.value = false
    if (captchaTestRef.value) captchaTestRef.value.reset()
  }
}
onMounted(load)
onBeforeUnmount(() => { disposed = true; settingsSeq++; appearanceSeq++; appearanceActionSeq++ })
</script>

<template>
  <div>
    <!-- 站点设置（env 迁 UI），按后端 group 分节 -->
    <div class="card">
      <h2 style="margin-top: 0;">{{ t('admin.settings.cardTitle') }}</h2>
      <div class="error" role="alert" v-if="setError">{{ setError }}</div>
      <div class="success" role="status" v-if="setOk">{{ setOk }}</div>
      <template v-for="grp in groupedSettings" :key="grp.id">
        <h3 class="settings-group-title">{{ groupTitle(grp.id) }}</h3>
        <div class="row setting-row" v-for="s in grp.items" :key="s.key">
          <!-- Three layers, three jobs: the title is what an operator scans,
               the sentence is what they read only when a choice is unclear,
               and the raw option key is what they grep for in the logs.
               Below 720px the sentence folds behind the "?" toggle. -->
          <div class="setting-label">
            <div class="setting-title-line">
              <span class="setting-title" :title="t(s.descKey)">{{ settingLabel(s) }}</span>
              <code class="setting-key">{{ s.key }}</code>
              <button type="button" class="setting-help"
                      :aria-expanded="descOpen.has(s.key) ? 'true' : 'false'"
                      :aria-controls="`setting-desc-${s.key}`"
                      :aria-label="t('admin.settings.descToggle', { title: settingLabel(s) })"
                      @click="toggleDesc(s.key)">?</button>
            </div>
            <p class="setting-desc" :class="{ open: descOpen.has(s.key) }" :id="`setting-desc-${s.key}`">{{ t(s.descKey) }}</p>
          </div>
          <input v-if="boolKeys.has(s.key)"
                 type="checkbox" v-model="s.value" true-value="1" false-value="0" />
          <textarea v-else-if="!s.secret && textKeys.has(s.key)"
                    v-model="s.value" :style="s.key.startsWith('union_oauth2_sig_') ? 'max-width: 360px; min-height: 72px; font-family: monospace; font-size: var(--fs-xs);' : 'max-width: 360px; min-height: 40px;'"></textarea>
          <select v-else-if="s.key === 'player_name_rule'" v-model="s.value" style="max-width: 160px;">
            <option value="official">{{ t('admin.settings.ruleOfficial') }}</option>
            <option value="cjk">{{ t('admin.settings.ruleCjk') }}</option>
            <option value="utf8">{{ t('admin.settings.ruleUtf8') }}</option>
            <option value="custom">{{ t('admin.settings.ruleCustom') }}</option>
          </select>
          <select v-else-if="s.key === 'union_queryemail_mode'" v-model="s.value" style="max-width: 160px;">
            <option value="full">{{ t('admin.settings.emailFull') }}</option>
            <option value="off">{{ t('admin.settings.emailOff') }}</option>
          </select>
          <select v-else-if="s.key === 'captcha_provider'" v-model="s.value" style="max-width: 200px;">
            <option value="none">{{ t('admin.settings.captchaProviderNone') }}</option>
            <option value="turnstile">{{ t('admin.settings.captchaProviderTurnstile') }}</option>
            <option value="hcaptcha">{{ t('admin.settings.captchaProviderHCaptcha') }}</option>
            <option value="recaptcha">{{ t('admin.settings.captchaProviderRecaptcha') }}</option>
          </select>
          <input v-else v-model="s.value" :type="s.secret ? 'password' : 'text'" style="max-width: 300px;"
                 :placeholder="secretHint(s)" autocomplete="new-password" />
          <button @click="saveSetting(s)">{{ t('common.save') }}</button>
          <button v-if="s.secret && s.set" class="secondary" @click="clearSetting(s)">{{ t('admin.settingsClear') }}</button>
          <span class="muted" style="font-size: var(--fs-xs);">{{ s.restart ? t('admin.settings.restartLater') : t('admin.settings.applyNow') }}</span>
        </div>
        <!-- The manual push belongs to the switch that gates it: same section,
             directly under the row, instead of a card-footer orphan. -->
        <template v-if="grp.id === 'indexnow'">
          <div class="row" v-if="indexnowOn" style="margin-top: 8px; align-items: center; flex-wrap: wrap;">
            <button :disabled="indexnowBusy" @click="indexnowPush">
              {{ indexnowBusy ? t('admin.settings.indexnowPushBusy') : t('admin.settings.indexnowPush') }}
            </button>
            <span class="muted" style="font-size: var(--fs-xs);">{{ t('admin.settings.indexnowPushHint') }}</span>
          </div>
          <div class="success" role="status" v-if="indexnowMsg">{{ indexnowMsg }}</div>
          <div class="error" role="alert" v-if="indexnowErr">{{ indexnowErr }}</div>
          <div v-if="indexnowOn" class="indexnow-ledger">
            <div class="row" style="margin-top: 8px; gap: 8px; align-items: center; flex-wrap: wrap;">
              <span class="muted indexnow-counts">{{ t('admin.settings.indexnowQueueCounts', indexnowCounts) }}</span>
              <button type="button" class="secondary" :disabled="indexnowRetryBusy || !indexnowCounts.failed" @click="indexnowRetryFailed">
                {{ indexnowRetryBusy ? t('admin.settings.indexnowRetryBusy') : t('admin.settings.indexnowRetryFailed') }}
              </button>
            </div>
            <div class="success" role="status" v-if="indexnowRetryMsg">{{ indexnowRetryMsg }}</div>
            <div class="error" role="alert" v-if="indexnowSubsErr">{{ indexnowSubsErr }}</div>
            <h4 class="indexnow-recent-title">{{ t('admin.settings.indexnowRecentTitle') }}</h4>
            <p class="muted indexnow-counts" v-if="!indexnowSubs.length">{{ t('admin.settings.indexnowNoSubs') }}</p>
            <ul class="indexnow-subs" v-else>
              <li v-for="sub in indexnowSubs" :key="sub.id" class="indexnow-sub">
                <span class="badge indexnow-status" :class="'indexnow-' + sub.status">{{ indexnowStatusText(sub.status) }}</span>
                <code class="indexnow-url" :title="sub.url">{{ sub.url }}</code>
                <span class="muted indexnow-meta">
                  {{ t('admin.settings.indexnowAttempts', { n: sub.attempts }) }} · {{ t('admin.settings.indexnowHTTPStatus', { status: sub.lastHttpStatus || '—' }) }} · {{ sub.nextAttemptAt ? t('admin.settings.indexnowNextAttempt', { when: formatWhen(sub.nextAttemptAt) }) : t('admin.settings.indexnowUpdatedAt', { when: formatWhen(sub.updatedAt) }) }}{{ sub.lastError ? ' · ' + sub.lastError : '' }}
                </span>
              </li>
            </ul>
          </div>
        </template>
        <!-- Captcha self-test (M4): lives under the switch and keys that gate
             it, like the IndexNow push above. Disabled until the saved config
             actually enables the check. -->
        <template v-if="grp.id === 'captcha'">
          <div class="row" v-if="captchaCfg.ready" style="margin-top: 8px; align-items: center; flex-wrap: wrap;">
            <CaptchaWidget :ref="setCaptchaTestRef"
                           :key="captchaCfg.provider + '|' + captchaCfg.siteKey + '|' + captchaCfg.invisible"
                           :provider="captchaCfg.provider" :site-key="captchaCfg.siteKey"
                           :invisible="captchaCfg.invisible" :lang="locale" />
          </div>
          <div class="row" style="margin-top: 8px; align-items: center; flex-wrap: wrap;">
            <button type="button" :disabled="!captchaCfg.ready || captchaTesting" @click="captchaTest">
              {{ captchaTesting ? t('admin.settings.captchaTestBusy') : t('admin.settings.captchaTest') }}
            </button>
            <span class="muted" style="font-size: var(--fs-xs);">
              {{ captchaCfg.ready ? t('admin.settings.captchaTestHint') : t('admin.settings.captchaTestNotReady') }}
            </span>
          </div>
          <div class="success" role="status" v-if="captchaMsg">{{ captchaMsg }}</div>
          <div class="error" role="alert" v-if="captchaErr">{{ captchaErr }}</div>
        </template>
      </template>
    </div>

    <SeoSection />

    <!-- Appearance: themes + custom CSS/JS（失败卡外可见 + 重试） -->
    <div class="card" v-if="!appearance && appearError">
      <h2>{{ t('admin.appearance.title') }}</h2>
      <div class="error" role="alert">{{ appearError }}</div>
      <button class="secondary" style="margin-top: 12px;" @click="loadAppearance">{{ t('common.retry') }}</button>
    </div>
    <div class="card" v-if="appearance">
      <h2>{{ t('admin.appearance.title') }}</h2>
      <label for="ap-theme">{{ t('admin.appearance.activeTheme') }}</label>
      <select id="ap-theme" v-model="appearance.active_theme" style="max-width: 320px;">
        <option value="">{{ t('admin.appearance.noTheme') }}</option>
        <option v-for="th in themes" :key="th.id" :value="th.id">{{ th.name }}（{{ th.version }}）</option>
      </select>
      <div class="muted" v-if="!themes.length" style="font-size: var(--fs-xs);">
        {{ t('admin.appearance.themeDirHint') }}
      </div>
      <label style="margin-top: 12px;" for="ap-footer-text">{{ t('admin.appearance.footerText') }} <span class="muted">{{ '{year} / {site_name} / {site_url}' }}</span></label>
      <textarea id="ap-footer-text" v-model="appearance.footer_text" rows="3" maxlength="1000" :placeholder="t('admin.appearance.footerPlaceholder')"></textarea>
      <label style="margin-top: 12px;">{{ t('admin.appearance.footerLinks', { max: 8 }) }}</label>
      <div v-for="(link, i) in appearance.footer_links" :key="i" class="row" style="gap: 8px; margin-bottom: 8px; flex-wrap: wrap;">
        <input v-model="link.label" maxlength="40" :placeholder="t('admin.appearance.footerLinkName')" style="max-width: 180px;" />
        <input v-model="link.url" maxlength="2048" placeholder="https://" style="max-width: 420px;" />
        <button class="secondary" type="button" @click="appearance.footer_links.splice(i, 1)">{{ t('common.delete') }}</button>
      </div>
      <button class="secondary" type="button" v-if="appearance.footer_links.length < 8" @click="appearance.footer_links.push({ label: '', url: '' })">{{ t('admin.appearance.addLink') }}</button>
      <p class="muted" style="font-size: var(--fs-xs); margin-top: 8px;">{{ t('admin.appearance.footerPublicHint') }}</p>
      <label style="margin-top: 12px;" for="ap-css">{{ t('admin.appearance.css') }}</label>
      <textarea id="ap-css" v-model="appearance.custom_css" rows="5" placeholder=".card { border-radius: 16px; }"></textarea>
      <label for="ap-js">{{ t('admin.appearance.js') }}</label>
      <textarea id="ap-js" v-model="appearance.custom_js" rows="4" placeholder="document.addEventListener('DOMContentLoaded', () => { /* ... */ })"></textarea>
      <div class="muted" style="font-size: var(--fs-xs); margin-top: 8px;">
        {{ t('admin.appearance.jsTrustHint') }}
        {{ t('admin.appearance.jsDomHint') }}
        {{ t('admin.appearance.jsCspHint') }}
      </div>
      <div class="row" style="margin-top: 12px;">
        <button @click="appearSave">{{ t('admin.appearance.save') }}</button>
        <span class="success" role="status" v-if="appearOk">{{ appearOk }}</span>
      </div>
      <div class="error" role="alert" v-if="appearError">{{ appearError }}</div>
      <ThemeMarketSection @changed="loadAppearance" />
    </div>

    <OidcClientsCard />
  </div>
</template>

<style scoped>
/* settings section titles: quiet dividers between grouped knobs */
.settings-group-title {
  font-size: var(--fs-xs); font-weight: 700; color: var(--muted);
  margin: 24px 0 4px; padding: 16px 0 8px;
  border-top: 1px solid var(--border);
}
.settings-group-title:first-of-type { border-top: none; padding-top: 4px; margin-top: 16px; }

/* one setting = title line (title + raw key) over a muted sentence; the
   controls keep their own column on the right */
.setting-row { margin-top: 12px; align-items: flex-start; }
.setting-label { width: 320px; flex-shrink: 0; }
.setting-title-line { display: flex; align-items: baseline; gap: 8px; flex-wrap: wrap; }
.setting-title { font-weight: 600; font-size: var(--fs-xs); }
.setting-key { font-family: var(--mono, monospace); font-size: 12px; color: var(--muted); opacity: 0.75; }
.setting-desc { margin: 4px 0 0; font-size: var(--fs-xs); font-weight: 400; color: var(--muted); line-height: 1.55; max-width: 72ch; }
.setting-help {
  display: none; align-items: center; justify-content: center;
  width: 20px; height: 20px; padding: 0; border-radius: 50%;
  border: 1px solid var(--border); background: transparent; color: var(--muted);
  font-size: 12px; line-height: 1; cursor: pointer;
}
@media (max-width: 720px) {
  .setting-row { flex-wrap: wrap; }
  .setting-label { width: 100%; }
  .setting-desc { display: none; }
  .setting-desc.open { display: block; }
  .setting-help { display: inline-flex; }
}

/* IndexNow submit ledger (M7): counts, newest ten rows and the retry action */
.indexnow-ledger { margin-top: 8px; }
.indexnow-counts { font-size: var(--fs-xs); }
.indexnow-recent-title { font-size: var(--fs-xs); font-weight: 600; margin: 12px 0 4px; color: var(--muted); }
.indexnow-subs { list-style: none; padding: 0; margin: 8px 0 0; display: flex; flex-direction: column; gap: 8px; }
.indexnow-sub { border: 1px solid var(--border); border-radius: var(--r-m); padding: 8px 12px; display: flex; flex-direction: column; gap: 4px; }
.indexnow-status { align-self: flex-start; }
.indexnow-url { font-family: var(--mono, monospace); font-size: var(--fs-xs); overflow-wrap: anywhere; }
.indexnow-meta { font-size: var(--fs-xs); overflow-wrap: anywhere; }
.indexnow-sub .indexnow-failed { color: var(--danger); border-color: currentColor; }
</style>
