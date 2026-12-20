<script setup>
// StatusView: read-only runtime facts (运行状态, blessing parity B1) —
// build metadata, runtime/environment, site paths, dependencies and modules —
// plus the deployment self-check (U16), which reads live configuration rather
// than the boot snapshot and is therefore fetched separately.
import { computed, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { fetchJSON, downloadFile } from '../../adminApi.js'
import { formatWhen } from '../../format.js'

const { t } = useI18n()
const status = ref(null)
const error = ref('')

const diag = ref(null)
const diagError = ref('')
const diagBusy = ref(false)
const mailBusy = ref(false)
const mailMsg = ref('')
const mailErr = ref('')

// Diagnostics archive export (M2.2)
const exportBusy = ref(false)
const exportErr = ref('')
const exportOk = ref('')

// Live log viewer (M2.2): newest first, paged back with cursors. Auto-refresh
// only polls the first page — once the operator loaded older lines a poll
// would pull the list out from under them, so it pauses for that view.
const logRows = ref([])
const logLevel = ref('')
const logQuery = ref('')
const logCursor = ref('')
const logHasMore = ref(false)
const logPaged = ref(false)
const logBusy = ref(false)
const logErr = ref('')
const logAuto = ref(false)
let logSeq = 0
let logPoll = null

function stopLogPoll() {
  if (logPoll) { clearInterval(logPoll); logPoll = null }
}

async function loadLogs(append = false) {
  if (logBusy.value) return
  logBusy.value = true
  logErr.value = ''
  const mine = ++logSeq
  const qs = new URLSearchParams({ limit: '200' })
  if (logLevel.value) qs.set('level', logLevel.value)
  if (logQuery.value.trim()) qs.set('q', logQuery.value.trim())
  if (append && logCursor.value) qs.set('cursor', logCursor.value)
  try {
    const d = await fetchJSON(`/api/admin/v1/diagnostics/logs?${qs}`)
    if (mine !== logSeq) return
    const entries = d.entries || []
    logRows.value = append ? [...logRows.value, ...entries] : entries
    logCursor.value = d.next_cursor || ''
    logHasMore.value = !!d.next_cursor
  } catch (e) {
    if (mine === logSeq) logErr.value = e.message
  } finally {
    if (mine === logSeq) logBusy.value = false
  }
}

function searchLogs() {
  logPaged.value = false
  logCursor.value = ''
  logHasMore.value = false
  loadLogs(false)
}

function moreLogs() {
  if (!logHasMore.value || logBusy.value) return
  logPaged.value = true
  loadLogs(true)
}

watch(logAuto, (on) => {
  stopLogPoll()
  if (!on) return
  if (!logPaged.value) loadLogs(false)
  logPoll = setInterval(() => {
    if (!logPaged.value && !logBusy.value) loadLogs(false)
  }, 5000)
})

const logLevelClass = (l) => ({ ERROR: 'danger', WARN: 'gold' }[String(l || '').toUpperCase()] || 'dim')

async function exportBundle() {
  if (exportBusy.value) return
  exportBusy.value = true
  exportErr.value = ''
  exportOk.value = ''
  try {
    const name = await downloadFile('/api/admin/v1/diagnostics/export', 'skin-nexus-diagnostics.zip')
    exportOk.value = t('admin.diagBundleExportDone', { name })
  } catch (e) { exportErr.value = e.message } finally { exportBusy.value = false }
}

const build = computed(() => {
  const s = status.value || {}
  return s.build || { version: s.version || '', commit: '', time: '', branch: '' }
})
const runtime = computed(() => (status.value && status.value.runtime) || {})
const environment = computed(() => (status.value && status.value.environment) || {})
const modules = computed(() => (status.value && status.value.modules) || {})

const diagClass = { ok: 'ok', warn: 'gold', fail: 'danger', skip: 'dim' }
const diagStateClass = (s) => diagClass[s] || 'dim'

const shortCommit = (v) => (v && v !== 'unknown' ? String(v).slice(0, 12) : '—')
const show = (v) => (v === undefined || v === null || v === '' ? '—' : String(v))

function formatTime(v) {
  if (!v || v === 'unknown') return '—'
  return formatWhen(v)
}

function formatUptime(sec) {
  const n = Number(sec)
  if (!Number.isFinite(n) || n < 0) return '—'
  const d = Math.floor(n / 86400)
  const h = Math.floor((n % 86400) / 3600)
  const m = Math.floor((n % 3600) / 60)
  const s = Math.floor(n % 60)
  if (d) return `${d}d ${h}h ${m}m`
  if (h) return `${h}h ${m}m`
  if (m) return `${m}m ${s}s`
  return `${s}s`
}

async function loadDiag() {
  if (diagBusy.value) return
  diagBusy.value = true
  diagError.value = ''
  try {
    diag.value = await fetchJSON('/api/admin/v1/diagnostics')
  } catch (e) { diagError.value = e.message } finally { diagBusy.value = false }
}

// The endpoint takes no recipient (it is the caller's own address), so there is
// nothing to pass and nothing to relay.
async function sendTestMail() {
  if (mailBusy.value) return
  mailBusy.value = true
  mailMsg.value = ''
  mailErr.value = ''
  try {
    const d = await fetchJSON('/api/admin/v1/mail-test', { method: 'POST' })
    mailMsg.value = t('admin.diagMailSent', { to: d.to, host: d.host })
  } catch (e) { mailErr.value = e.message } finally { mailBusy.value = false }
}

onMounted(async () => {
  error.value = ''
  try {
    status.value = await fetchJSON('/api/admin/v1/status')
  } catch (e) { error.value = e.message }
  loadDiag()
  loadLogs(false)
})

onBeforeUnmount(() => {
  logSeq++
  stopLogPoll()
})
</script>

<template>
  <div class="card">
    <h2 style="margin-top: 0;">{{ t('admin.statusTitle') }}</h2>
    <div class="error" role="alert" v-if="error">{{ error }}</div>

    <template v-if="status">
      <section class="status-section">
        <h3>{{ t('admin.statusBuildTitle') }}</h3>
        <div class="status-grid">
          <div class="status-item"><span class="k">{{ t('admin.statusVersion') }}</span><span class="v">{{ show(build.version) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusCommit') }}</span><span class="v" :title="build.commit">{{ shortCommit(build.commit) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusBuildTime') }}</span><span class="v">{{ formatTime(build.time) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusBranch') }}</span><span class="v">{{ show(build.branch) }}</span></div>
        </div>
      </section>

      <section class="status-section">
        <h3>{{ t('admin.statusRuntimeTitle') }}</h3>
        <div class="status-grid">
          <div class="status-item"><span class="k">{{ t('admin.statusEnvironment') }}</span><span class="v">{{ show(environment.name) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusGo') }}</span><span class="v">{{ show(runtime.goVersion || status.goVersion) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusOS') }}</span><span class="v">{{ show(runtime.os) }} / {{ show(runtime.arch) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusHostname') }}</span><span class="v">{{ show(runtime.hostname) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusContainer') }}</span><span class="v">{{ show(runtime.container) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusPID') }}</span><span class="v">{{ show(runtime.pid) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusStarted') }}</span><span class="v">{{ formatTime(runtime.startedAt) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusUptime') }}</span><span class="v">{{ formatUptime(runtime.uptimeSeconds) }}</span></div>
        </div>
      </section>

      <section class="status-section">
        <h3>{{ t('admin.statusSiteTitle') }}</h3>
        <div class="status-grid">
          <div class="status-item"><span class="k">{{ t('admin.statusSiteName') }}</span><span class="v">{{ show(environment.siteName) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusSiteURL') }}</span><span class="v">{{ show(environment.baseURL) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusListen') }}</span><span class="v">{{ show(environment.listen) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusDataDir') }}</span><span class="v" :title="environment.dataDir">{{ show(environment.dataDir) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusMigrationsDir') }}</span><span class="v" :title="environment.migrationsDir">{{ show(environment.migrationsDir) }}</span></div>
        </div>
      </section>

      <section class="status-section">
        <h3>{{ t('admin.statusDepsTitle') }}</h3>
        <div class="status-grid">
          <div class="status-item"><span class="k">{{ t('admin.statusDatabase') }}</span><span class="v">{{ show(status.dbEngine) }} {{ show(status.dbVersion) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusMigration') }}</span><span class="v">{{ show(status.migration) }}</span></div>
          <div class="status-item"><span class="k">{{ t('admin.statusMailFailures') }}</span><span class="v">{{ show(status.mailFailures24h) }}</span></div>
        </div>
        <div class="status-badges">
          <span class="badge" :class="{ dim: !modules.union }">
            {{ t('admin.statusUnion') }} {{ modules.union ? t('admin.moduleOn') : t('admin.moduleOff') }}
          </span>
          <span class="badge" :class="{ dim: !modules.appearance }">
            {{ t('admin.statusAppearance') }} {{ modules.appearance ? t('admin.moduleOn') : t('admin.moduleOff') }}
          </span>
          <span class="badge" :class="{ dim: !modules.oidc }">
            {{ t('admin.statusOIDC') }} {{ modules.oidc ? t('admin.moduleOn') : t('admin.moduleOff') }}
          </span>
          <span class="badge">{{ t('admin.signKeyFingerprint') }} {{ show(status.signKeyFingerprint) }}</span>
        </div>
      </section>
    </template>

    <section class="status-section">
      <div class="diag-head">
        <h3>{{ t('admin.diagTitle') }}</h3>
        <div class="diag-head-actions">
          <button class="secondary" :disabled="exportBusy" @click="exportBundle">
            {{ exportBusy ? t('admin.diagBundleExporting') : t('admin.diagBundleExport') }}
          </button>
          <button class="secondary" :disabled="diagBusy" @click="loadDiag">
            {{ diagBusy ? t('admin.diagChecking') : t('admin.diagRecheck') }}
          </button>
        </div>
      </div>
      <div class="muted diag-intro">{{ t('admin.diagIntro') }}</div>
      <div class="success" role="status" v-if="exportOk">{{ exportOk }}</div>
      <div class="error" role="alert" v-if="exportErr">{{ exportErr }}</div>
      <div class="error" role="alert" v-if="diagError">{{ diagError }}</div>
      <template v-if="diag && diag.items">
        <div class="diag-row" v-for="it in diag.items" :key="it.id">
          <span class="badge" :class="diagStateClass(it.state)">{{ t('admin.diagState.' + it.state) }}</span>
          <div class="diag-body">
            <div class="diag-name">{{ t('admin.diag.' + it.id) }}</div>
            <div class="diag-value" v-if="it.value">{{ it.value }}</div>
            <div class="diag-fix" v-if="it.state !== 'ok' && it.fix">{{ t('admin.diagFix.' + it.fix) }}</div>
            <template v-if="it.id === 'mail'">
              <button class="secondary" :disabled="mailBusy" @click="sendTestMail">
                {{ mailBusy ? t('admin.diagMailTesting') : t('admin.diagMailTest') }}
              </button>
              <div class="success" role="status" v-if="mailMsg">{{ mailMsg }}</div>
              <div class="error" role="alert" v-if="mailErr">{{ mailErr }}</div>
            </template>
          </div>
        </div>
        <div class="muted diag-at">{{ t('admin.diagCheckedAt') }} {{ formatTime(diag.checked_at) }}</div>
      </template>
    </section>

    <section class="status-section">
      <div class="diag-head">
        <h3>{{ t('admin.logsTitle') }}</h3>
      </div>
      <div class="muted diag-intro">{{ t('admin.logsHint') }}</div>
      <div class="logs-bar">
        <select v-model="logLevel" @change="searchLogs" :aria-label="t('admin.logsLevel')" style="max-width: 160px;">
          <option value="">{{ t('admin.logsLevelAll') }}</option>
          <option value="error">{{ t('admin.logsLevelError') }}</option>
          <option value="warn">{{ t('admin.logsLevelWarn') }}</option>
          <option value="info">{{ t('admin.logsLevelInfo') }}</option>
          <option value="debug">{{ t('admin.logsLevelDebug') }}</option>
        </select>
        <input v-model="logQuery" :placeholder="t('admin.logsSearchPlaceholder')" style="max-width: 240px;"
               :aria-label="t('admin.logsSearchPlaceholder')" @keyup.enter="searchLogs" />
        <button class="secondary" :disabled="logBusy" @click="searchLogs">{{ t('admin.logsRefresh') }}</button>
        <label class="logs-auto"><input type="checkbox" v-model="logAuto" /> {{ t('admin.logsAuto') }}</label>
        <span class="muted" v-if="logBusy">{{ t('common.loading') }}</span>
      </div>
      <div class="error" role="alert" v-if="logErr">{{ logErr }}</div>
      <div class="logs-box" v-if="logRows.length">
        <div class="log-line" v-for="(row, i) in logRows" :key="i">
          <span class="badge log-level" :class="logLevelClass(row.level)">{{ row.level || '—' }}</span>
          <span class="log-text">{{ row.line }}</span>
        </div>
      </div>
      <p class="muted" v-else-if="!logBusy && !logErr">{{ t('admin.logsEmpty') }}</p>
      <button class="secondary" style="margin-top: 12px;" v-if="logHasMore" :disabled="logBusy" @click="moreLogs">
        {{ t('admin.logsOlder') }}
      </button>
    </section>
  </div>
</template>

<style scoped>
.status-section { margin-top: 24px; padding-top: 20px; border-top: 1px solid var(--line); }
.status-section:first-of-type { margin-top: 0; padding-top: 0; border-top: 0; }
.status-section h3 { margin: 0 0 12px; font-size: var(--fs-m); }
.status-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(210px, 1fr)); gap: 12px 24px; }
.status-item { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.status-item .k { color: var(--muted); font-size: var(--fs-xs); }
.status-item .v { color: var(--text); font-size: var(--fs-s); overflow-wrap: anywhere; }
.status-badges { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 16px; }
.diag-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.diag-head h3 { margin: 0; }
.diag-head-actions { display: flex; gap: 8px; flex-wrap: wrap; }
.diag-intro { font-size: var(--fs-xs); margin: 8px 0 16px; }
.logs-bar { display: flex; gap: 8px; flex-wrap: wrap; align-items: center; margin: 0 0 12px; }
.logs-auto { display: inline-flex; align-items: center; gap: 4px; font-size: var(--fs-xs); color: var(--muted); }
.logs-box { max-height: 480px; overflow: auto; border: 1px solid var(--line); border-radius: 8px; padding: 8px; }
.log-line { display: flex; gap: 8px; align-items: flex-start; padding: 4px 0; border-top: 1px solid var(--line); }
.log-line:first-child { border-top: 0; }
.log-level { flex: 0 0 auto; min-width: 4.5em; text-align: center; font-size: var(--fs-xs); }
.log-text { font-family: var(--mono, ui-monospace, monospace); font-size: var(--fs-xs); color: var(--text); white-space: pre-wrap; overflow-wrap: anywhere; min-width: 0; }
.diag-row { display: flex; gap: 12px; align-items: flex-start; padding: 12px 0; border-top: 1px solid var(--line); }
.diag-row:first-of-type { border-top: 0; }
.diag-row .badge { flex: 0 0 auto; min-width: 5.5em; text-align: center; }
.diag-body { min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.diag-name { font-size: var(--fs-s); color: var(--text); }
.diag-value { font-size: var(--fs-xs); color: var(--muted); overflow-wrap: anywhere; }
.diag-fix { font-size: var(--fs-xs); color: var(--text); }
.diag-at { font-size: var(--fs-xs); margin-top: 12px; }
</style>
