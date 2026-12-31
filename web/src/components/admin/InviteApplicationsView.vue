<script setup>
// InviteApplicationsView: off-campus invitation requests, reviewed like an
// inbox — the queue on the left, the selected application on the right, one of
// the two at a time on a narrow screen. The open application lives in the URL
// (?ref=), because the notification that leads here is a link.
//
// Two rules the server enforces and this page must not blur: the first decision
// wins (a 409 is answered by re-reading, never by re-sending), and everything an
// applicant typed is text — interpolated, never parsed as markup.
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { inviteApplications } from '../../api.js'
import { guard401 } from '../../session.js'
import { formatWhen } from '../../format.js'
import { APPLICATIONS_PATH, applicationURL, isApplicationRef } from '../../inviteApplication.js'
import DialogPanel from '../DialogPanel.vue'
import EmptyState from '../EmptyState.vue'
import Pager from '../Pager.vue'

const { t } = useI18n()

const filters = [
  { id: 'pending', labelKey: 'adminApplications.statusPending' },
  { id: 'approved', labelKey: 'adminApplications.statusApproved' },
  { id: 'rejected', labelKey: 'adminApplications.statusRejected' },
  { id: 'expired', labelKey: 'adminApplications.statusExpired' },
  { id: '', labelKey: 'adminApplications.statusAll' },
]
const perPage = 20
const reasonMax = 300

const status = ref('pending')
const page = ref(1)
const items = ref([])
const total = ref(0)
const listLoading = ref(false)
const listError = ref('')
const linkError = ref('')
const pages = computed(() => Math.max(1, Math.ceil(total.value / perPage)))

const selected = ref('')
const detail = ref(null)
const detailLoading = ref(false)
const detailError = ref('')
const notice = ref('')
const conflict = ref('')
const heading = ref(null)

const dialog = ref('') // '' | 'approve' | 'reject'
const reason = ref('')
const reasonError = ref('')
const reasonField = ref(null)
const busy = ref(false)
// Code points, not UTF-16 units: the server counts runes.
const reasonLength = computed(() => [...reason.value.trim()].length)

// Late answers are dropped by generation: the list and the detail are separate
// reads, and either can be superseded while the other is still current.
let listSeq = 0
let detailSeq = 0
let disposed = false

const badges = {
  pending: { tone: 'gold', labelKey: 'adminApplications.statusPending' },
  approved: { tone: 'ok', labelKey: 'adminApplications.statusApproved' },
  used: { tone: 'jade', labelKey: 'adminApplications.statusUsed' },
  rejected: { tone: 'danger', labelKey: 'adminApplications.statusRejected' },
  expired: { tone: 'dim', labelKey: 'adminApplications.statusExpired' },
}
function badgeOf(a) {
  return badges[a.status === 'approved' && a.used === true ? 'used' : a.status] || badges.expired
}
function nameOf(a) {
  return a.displayName || t('adminApplications.scrubbedName')
}
// The API speaks UTC unix seconds and uses 0 for "has not happened".
function when(sec) {
  return sec > 0 ? formatWhen(new Date(sec * 1000)) : '—'
}
function timeLeft(sec) {
  const hours = Math.floor((sec * 1000 - Date.now()) / 3600000)
  if (hours < 1) return t('adminApplications.leftSoon')
  if (hours < 24) return t('adminApplications.leftHours', { n: hours })
  return t('adminApplications.leftDays', { n: Math.floor(hours / 24) })
}
const expiryLabel = computed(() => {
  const s = detail.value ? detail.value.status : ''
  if (s === 'pending') return t('adminApplications.reviewBy')
  return s === 'expired' ? t('adminApplications.expiredAt') : t('adminApplications.receiptUntil')
})
const outcome = computed(() => {
  const a = detail.value
  if (!a) return ''
  if (a.status === 'approved') return a.used === true ? t('adminApplications.outcomeUsed') : t('adminApplications.outcomeApproved')
  if (a.status === 'rejected') return t('adminApplications.outcomeRejected')
  if (a.status === 'expired') return t('adminApplications.outcomeExpired')
  return ''
})

async function loadList() {
  if (disposed) return
  const mine = ++listSeq
  listLoading.value = true
  listError.value = ''
  try {
    const d = await inviteApplications.list(status.value, page.value, perPage)
    if (mine !== listSeq) return
    items.value = d.items || []
    total.value = d.total || 0
    // Deciding the last row of the last page empties that page.
    if (!items.value.length && page.value > pages.value) {
      page.value = pages.value
      loadList()
    }
  } catch (e) {
    if (mine === listSeq && !guard401(e)) listError.value = e.message
  } finally {
    if (mine === listSeq) listLoading.value = false
  }
}

function setStatus(id) {
  status.value = id
  page.value = 1
  items.value = []
  total.value = 0
  loadList()
}
function turnTo(p) {
  page.value = p
  loadList()
}

async function loadDetail() {
  if (disposed || !selected.value) return
  const mine = ++detailSeq
  // Drop the old copy first: action buttons must never sit under a status that
  // is known to be out of date.
  detail.value = null
  detailLoading.value = true
  detailError.value = ''
  try {
    const a = await inviteApplications.get(selected.value)
    if (mine === detailSeq) detail.value = a
  } catch (e) {
    if (mine === detailSeq && !guard401(e)) {
      detailError.value = e.status === 404 ? t('adminApplications.notFound') : e.message
    }
  } finally {
    if (mine === detailSeq) detailLoading.value = false
  }
}

function clearDetail() {
  detailSeq++
  detail.value = null
  detailLoading.value = false
  detailError.value = ''
  notice.value = ''
  conflict.value = ''
  dialog.value = ''
  reason.value = ''
  reasonError.value = ''
}

async function show(refId) {
  clearDetail()
  selected.value = refId
  if (!refId) return
  await loadDetail()
  await nextTick()
  if (disposed || selected.value !== refId || !heading.value) return
  heading.value.focus?.({ preventScroll: true })
  heading.value.scrollIntoView?.({ block: 'nearest' })
}

function open(refId) {
  if (busy.value || (refId === selected.value && detail.value)) return
  linkError.value = ''
  history.pushState({ admin: APPLICATIONS_PATH }, '', applicationURL(refId))
  show(refId)
}
function back() {
  if (busy.value) return
  history.pushState({ admin: APPLICATIONS_PATH }, '', APPLICATIONS_PATH)
  show('')
}

// The address bar is the source of truth on arrival and on back/forward.
function readURL() {
  if (location.pathname !== APPLICATIONS_PATH) return
  const wanted = new URLSearchParams(location.search).get('ref')
  const valid = isApplicationRef(wanted)
  show(valid ? wanted : '')
  linkError.value = wanted !== null && !valid ? t('adminApplications.badLink') : ''
}

function ask(kind) {
  if (busy.value || !detail.value || detail.value.status !== 'pending') return
  reasonError.value = ''
  dialog.value = kind
}
function submitReject() {
  if (reasonLength.value < 1 || reasonLength.value > reasonMax) {
    reasonError.value = t('adminApplications.rejectLength', { max: reasonMax })
    reasonField.value?.focus?.()
    return
  }
  const text = reason.value.trim()
  decide((id) => inviteApplications.reject(id, text), 'adminApplications.rejectedDone')
}
function submitApprove() {
  decide((id) => inviteApplications.approve(id), 'adminApplications.approvedDone')
}

async function decide(send, doneKey) {
  if (busy.value || !detail.value) return
  const id = detail.value.ref
  dialog.value = ''
  notice.value = ''
  conflict.value = ''
  detailError.value = ''
  busy.value = true
  try {
    const next = await send(id)
    loadList()
    if (disposed || selected.value !== id) return
    detail.value = next
    reason.value = ''
    notice.value = t(doneKey)
  } catch (e) {
    if (disposed || guard401(e) || selected.value !== id) return
    if (e.status >= 400 && e.status < 500 && e.status !== 409) {
      // Refused outright: nothing changed, and the typed reason is kept.
      detailError.value = e.message
      return
    }
    // 409: someone else decided first, or it expired. No answer or a 5xx: the
    // decision may or may not have landed. Either way only a fresh read knows,
    // and the request is never sent a second time on the operator's behalf.
    conflict.value = e.status === 409
      ? t('adminApplications.conflict')
      : t('adminApplications.unconfirmed', { message: e.message })
    loadList()
    await loadDetail()
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  readURL()
  loadList()
  window.addEventListener('popstate', readURL)
})
onBeforeUnmount(() => {
  disposed = true
  listSeq++
  detailSeq++
  window.removeEventListener('popstate', readURL)
})
</script>

<template>
  <div class="applications" :class="{ reading: selected }">
    <div class="card app-head">
      <h2>{{ t('adminApplications.title') }}</h2>
      <p class="muted">{{ t('adminApplications.hint') }}</p>
      <div class="tabs" role="group" :aria-label="t('adminApplications.filterLabel')">
        <button v-for="f in filters" :key="f.id" type="button" class="tab" :class="{ active: status === f.id }"
                :aria-pressed="status === f.id ? 'true' : 'false'" @click="setStatus(f.id)">{{ t(f.labelKey) }}</button>
        <span class="muted app-total" role="status">{{ t('adminApplications.total', { n: total }) }}</span>
      </div>
      <div class="error" role="alert" v-if="linkError">{{ linkError }}</div>
    </div>

    <div class="app-panes">
      <section class="card app-queue" :aria-label="t('adminApplications.listLabel')" :aria-busy="listLoading ? 'true' : 'false'">
        <div class="error" role="alert" v-if="listError">
          {{ listError }}
          <button type="button" class="secondary small" @click="loadList">{{ t('common.retry') }}</button>
        </div>
        <p class="muted" v-else-if="listLoading && !items.length">{{ t('common.loading') }}</p>
        <EmptyState v-else-if="!items.length"
                    :text="status === 'pending' ? t('adminApplications.emptyPending') : t('adminApplications.empty')" />
        <ul v-if="items.length" class="app-list">
          <li v-for="a in items" :key="a.ref">
            <button type="button" class="app-row" :class="{ active: selected === a.ref, waiting: a.status === 'pending' }"
                    :aria-current="selected === a.ref ? 'true' : undefined" @click="open(a.ref)">
              <span class="app-row-top">
                <span class="app-name">{{ nameOf(a) }}</span>
                <span class="badge" :class="badgeOf(a).tone">{{ t(badgeOf(a).labelKey) }}</span>
              </span>
              <span class="app-excerpt" v-if="a.reason">{{ a.reason }}</span>
              <span class="app-meta">
                <span>{{ when(a.createdAt) }}</span>
                <span v-if="a.status === 'pending'">{{ timeLeft(a.expiresAt) }}</span>
              </span>
            </button>
          </li>
        </ul>
        <Pager :page="page" :pages="pages" @update:page="turnTo" />
      </section>

      <section class="card app-detail" :aria-label="t('adminApplications.detailLabel')" :aria-busy="detailLoading || busy ? 'true' : 'false'">
        <button v-if="selected" type="button" class="secondary small app-back" :disabled="busy" @click="back">{{ t('adminApplications.back') }}</button>
        <div class="app-banner warn" role="alert" v-if="conflict">{{ conflict }}</div>
        <div class="app-banner good" role="status" v-if="notice">{{ notice }}</div>
        <div class="error" role="alert" v-if="detailError">
          {{ detailError }}
          <button v-if="selected && !detail" type="button" class="secondary small" @click="loadDetail">{{ t('common.retry') }}</button>
        </div>
        <p class="muted" v-if="detailLoading">{{ t('common.loading') }}</p>
        <EmptyState v-else-if="!selected" :text="t('adminApplications.pick')" />

        <template v-if="detail">
          <div class="app-title">
            <h3 ref="heading" tabindex="-1">{{ nameOf(detail) }}</h3>
            <span class="badge" :class="badgeOf(detail).tone">{{ t(badgeOf(detail).labelKey) }}</span>
          </div>
          <p class="muted app-outcome" v-if="outcome">{{ outcome }}</p>
          <dl class="app-facts">
            <div><dt>{{ t('adminApplications.ref') }}</dt><dd><code>{{ detail.ref }}</code></dd></div>
            <div v-if="detail.status !== 'expired'">
              <dt>{{ t('adminApplications.email') }}</dt>
              <dd>{{ detail.email || t('adminApplications.emailEmpty') }}</dd>
            </div>
            <div><dt>{{ t('adminApplications.createdAt') }}</dt><dd>{{ when(detail.createdAt) }}</dd></div>
            <div><dt>{{ expiryLabel }}</dt><dd>{{ when(detail.expiresAt) }}</dd></div>
            <template v-if="detail.reviewedAt > 0">
              <div><dt>{{ t('adminApplications.reviewedBy') }}</dt><dd>UID {{ detail.reviewedBy }}</dd></div>
              <div><dt>{{ t('adminApplications.reviewedAt') }}</dt><dd>{{ when(detail.reviewedAt) }}</dd></div>
            </template>
          </dl>
          <template v-if="detail.reason">
            <h4>{{ t('adminApplications.reason') }}</h4>
            <p class="app-text">{{ detail.reason }}</p>
          </template>
          <template v-if="detail.publicReason">
            <h4>{{ t('adminApplications.publicReason') }}</h4>
            <p class="app-text">{{ detail.publicReason }}</p>
          </template>
          <div class="app-actions" v-if="detail.status === 'pending'">
            <button type="button" :disabled="busy" @click="ask('approve')">{{ t('adminApplications.approve') }}</button>
            <button type="button" class="danger-outline" :disabled="busy" @click="ask('reject')">{{ t('adminApplications.reject') }}</button>
            <span class="muted" role="status" v-if="busy">{{ t('common.pleaseWait') }}</span>
          </div>
        </template>
      </section>
    </div>

    <DialogPanel :open="dialog === 'approve'" :title="t('adminApplications.approveTitle')"
                 :ok-text="t('adminApplications.approve')" @ok="submitApprove" @cancel="dialog = ''">
      <p class="app-dialog-text" v-if="detail">{{ t('adminApplications.approveBody', { name: nameOf(detail) }) }}</p>
    </DialogPanel>
    <DialogPanel :open="dialog === 'reject'" :title="t('adminApplications.rejectTitle')" danger
                 :ok-text="t('adminApplications.reject')" @ok="submitReject" @cancel="dialog = ''" @opened="reasonField?.focus?.()">
      <p class="app-dialog-text" v-if="detail">{{ t('adminApplications.rejectBody', { name: nameOf(detail) }) }}</p>
      <label for="app-reject-reason">{{ t('adminApplications.rejectLabel') }}</label>
      <textarea id="app-reject-reason" ref="reasonField" v-model="reason" rows="4"
                :aria-invalid="reasonError || reasonLength > reasonMax ? 'true' : 'false'"
                aria-describedby="app-reject-hint" @input="reasonError = ''"></textarea>
      <div class="app-counter" id="app-reject-hint">
        <span class="muted">{{ t('adminApplications.rejectHint') }}</span>
        <span :class="reasonLength > reasonMax ? 'over' : 'muted'">{{ reasonLength }} / {{ reasonMax }}</span>
      </div>
      <div class="error" role="alert" v-if="reasonError">{{ reasonError }}</div>
    </DialogPanel>
  </div>
</template>

<style scoped>
.app-head h2 { margin: 0 0 12px; }
.app-head p { margin: 0 0 16px; }
.app-total { margin-left: auto; }
.app-panes { display: grid; grid-template-columns: minmax(280px, 2fr) minmax(0, 3fr); gap: 16px; align-items: start; }
.app-queue { padding: 12px; }
.app-queue > .muted, .app-queue > .error { margin: 8px; }
.app-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 4px; }

/* A row is a button for the keyboard and a list entry for the eye. */
.app-row {
  position: relative; display: flex; flex-direction: column; gap: 4px;
  width: 100%; padding: 12px 12px 12px 20px; text-align: left; font-weight: 400;
  background: transparent; color: var(--text); border: 1px solid transparent; border-radius: var(--r-m);
}
.app-row:hover { background: var(--hover-wash); box-shadow: none; }
.app-row.active { background: var(--accent-wash); border-color: var(--accent); }
.app-row.waiting::before {
  content: ""; position: absolute; left: 8px; top: 20px; width: 6px; height: 6px;
  border-radius: 50%; background: var(--accent);
}
.app-row-top { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.app-row-top .badge { flex: none; }
.app-name { min-width: 0; font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.app-excerpt { color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.app-meta { display: flex; justify-content: space-between; gap: 8px; font-size: var(--fs-xs); color: var(--muted); }

.app-back { display: none; margin-bottom: 16px; }
.app-title { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.app-title h3 {
  margin: 0; font-size: var(--fs-l); min-width: 0; overflow-wrap: anywhere;
  scroll-margin-top: calc(var(--topbar-h) + 64px);
}
.app-title h3:focus { outline: none; }
.app-outcome { margin: 8px 0 0; }
.app-facts { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 16px; margin: 20px 0; }
.app-facts dt { font-size: var(--fs-xs); color: var(--muted); }
.app-facts dd { margin: 0; font-size: var(--fs-s); overflow-wrap: anywhere; }
.app-detail h4 { margin: 0 0 8px; font-size: var(--fs-s); }
.app-text {
  margin: 0 0 20px; padding: 12px 16px; border: 1px solid var(--line); border-radius: var(--r-m);
  background: var(--bg); font-size: var(--fs-s); white-space: pre-wrap; overflow-wrap: anywhere;
}
.app-actions { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; padding-top: 16px; border-top: 1px solid var(--line); }
.app-banner { margin-bottom: 16px; padding: 12px 16px; border: 1px solid var(--line-strong); border-radius: var(--r-m); font-size: var(--fs-s); }
.app-banner.warn { border-color: var(--gold); }
.app-banner.good { border-color: var(--ok); }
.app-dialog-text { margin: 0; font-size: var(--fs-s); overflow-wrap: anywhere; }
.app-counter { display: flex; justify-content: space-between; gap: 12px; margin-top: 4px; font-size: var(--fs-xs); }
.app-counter .muted { font-size: inherit; }
.app-counter .over { color: var(--danger-ink, var(--danger)); font-weight: 600; }

/* One pane at a time: the queue, or the application being read. */
@media (max-width: 1000px) {
  .app-panes { grid-template-columns: minmax(0, 1fr); }
  .applications:not(.reading) .app-detail, .reading .app-head, .reading .app-queue { display: none; }
  .app-back { display: inline-flex; align-items: center; }
}
@media (max-width: 640px) {
  .app-actions button { flex: 1 1 100%; min-height: 44px; }
  .app-facts { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
