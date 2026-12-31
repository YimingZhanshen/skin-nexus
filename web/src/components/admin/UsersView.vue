<script setup>
// UsersView: blessing 管理面板 用户管理 parity (B2) — table with search,
// pagination, and inline edits (email / nickname / verification /
// permission) on top of the P1 password-reset / delete actions.
//
// Permission guard semantics live server-side (adminapi.inlineGuard):
// strictly-lower targets only, no self-edit, ADMIN grant needs SUPER_ADMIN.
// The UI just renders the 403 message.
import { ref, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { fetchJSON } from '../../adminApi.js'
import { alertDialog, confirmDialog, promptDialog } from '../../dialog.js'
import Pager from '../Pager.vue'

const { t } = useI18n()

const users = ref([])
const total = ref(0)
const page = ref(1)
const pageSize = 50
const query = ref('')
const error = ref('')
const busy = ref(false) // in-flight guard: no double submit
let seq = 0
let disposed = false

async function load() {
  if (disposed) return
  const mine = ++seq
  error.value = ''
  try {
    const qs = new URLSearchParams({ page: String(page.value) })
    if (query.value.trim()) qs.set('q', query.value.trim())
    const d = await fetchJSON(`/api/admin/v1/users?${qs}`)
    if (mine !== seq) return
    users.value = d.users || []
    total.value = d.total || 0
  } catch (e) { if (mine === seq) error.value = e.message }
}

function search() {
  page.value = 1
  load()
}

function goPage(p) {
  if (p < 1 || (p - 1) * pageSize >= total.value || p === page.value) return
  page.value = p
  load()
}

async function adminResetPassword(u) {
  const pw = await promptDialog(t('admin.resetPwPrompt', { name: u.nickname, id: u.id }), '')
  if (!pw) return
  error.value = ''
  try {
    await fetchJSON(`/api/admin/v1/users/${u.id}/password`, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: pw }),
    })
    await alertDialog(t('admin.resetPwDone'))
  } catch (e) { error.value = e.message }
}

async function adminDeleteUser(u) {
  if (!(await confirmDialog(t('admin.deleteConfirm', { name: u.nickname, id: u.id }), { danger: true }))) return
  error.value = ''
  try {
    await fetchJSON(`/api/admin/v1/users/${u.id}`, { method: 'DELETE' })
    await load()
  } catch (e) { error.value = e.message }
}

// Reset a player's two-factor state (M3): clears the TOTP enrollment and
// every backup code. The inline guards (no self, strictly lower rank) answer
// server-side; the UI just renders the error.
async function adminReset2FA(u) {
  if (!(await confirmDialog(t('admin.reset2FAConfirm', { name: u.nickname, id: u.id }), { danger: true }))) return
  error.value = ''
  try {
    await fetchJSON(`/api/admin/v1/users/${u.id}/2fa`, { method: 'DELETE' })
    await load()
  } catch (e) { error.value = e.message }
}

// Reset every passkey of a player (M6): operator recovery for a lost device.
async function adminResetPasskeys(u) {
  if (!(await confirmDialog(t('admin.resetPasskeysConfirm', { name: u.nickname, id: u.id }), { danger: true }))) return
  error.value = ''
  try {
    await fetchJSON(`/api/admin/v1/users/${u.id}/passkeys`, { method: 'DELETE' })
    await load()
  } catch (e) { error.value = e.message }
}

// ---- inline edits ----

async function putUser(id, path, body) {
  if (busy.value) return false
  busy.value = true
  error.value = ''
  try {
    await fetchJSON(`/api/admin/v1/users/${id}/${path}`, {
      method: 'PUT', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
    return true
  } catch (e) {
    error.value = e.message
    return false
  } finally {
    busy.value = false
  }
}

function isCurrentUser(u, generation) {
  return !disposed && generation === seq && users.value.includes(u)
}

// A successful PUT starts a fresh list generation instead of patching a row
// that an older snapshot may overwrite. If pagination or filtering changed
// while the PUT was pending, that reload targets the current view and the
// detached row is left untouched.
async function saveEmail(u) {
  const generation = seq
  const prev = u.email
  if (await putUser(u.id, 'email', { email: u.email || '' })) {
    await load()
  } else {
    if (isCurrentUser(u, generation)) u.email = prev
    await load()
  }
}

async function saveNickname(u) {
  const generation = seq
  const prev = u.nickname
  if (await putUser(u.id, 'nickname', { nickname: u.nickname })) {
    await load()
  } else {
    if (isCurrentUser(u, generation)) u.nickname = prev
    await load()
  }
}

async function toggleVerified(u) {
  const next = Number(u.emailVerified) ? 0 : 1
  await putUser(u.id, 'verification', { verified: !!next })
  await load()
}

// Permission select: -1 banned / 0 normal / 1 admin. SUPER_ADMIN (2) is
// never grantable from the UI (blessing parity: setup-created only).
async function changePermission(u, ev) {
  const generation = seq
  const next = Number(ev.target.value)
  const prev = Number(u.permission)
  if (next === prev) return
  const label = (p) => t(`admin.perm${p}`)
  if (!(await confirmDialog(t('admin.permChangeConfirm', {
    name: u.nickname, id: u.id, from: label(prev), to: label(next),
  }), { danger: true }))) {
    if (isCurrentUser(u, generation)) ev.target.value = String(prev)
    return
  }
  if (await putUser(u.id, 'permission', { permission: next })) {
    await load()
  } else {
    if (isCurrentUser(u, generation)) ev.target.value = String(prev)
    await load()
  }
}

const pageMax = () => Math.max(1, Math.ceil(total.value / pageSize))

onMounted(load)
onBeforeUnmount(() => { disposed = true; seq++ })
</script>

<template>
  <div class="card">
    <h2 style="margin-top: 0;">{{ t('admin.usersTitle') }}</h2>
    <div class="row">
      <input v-model="query" :placeholder="t('admin.userSearchPlaceholder')" style="max-width: 260px;"
             @keyup.enter="search" />
      <button class="secondary" @click="search">{{ t('admin.search') }}</button>
      <span class="muted">{{ t('admin.userTotal', { total }) }}</span>
    </div>
    <div class="error" role="alert" v-if="error">{{ error }}</div>
    <p class="muted" v-if="!users.length && !error" style="margin-top: 12px;">{{ t('admin.usersEmpty') }}</p>
    <div class="table-scroll" v-if="users.length">
    <table class="users-table" style="margin-top: 12px;">
      <caption class="sr-only">{{ t('admin.usersTitle') }}</caption>
      <tr>
        <th scope="col">{{ t('admin.colId') }}</th><th scope="col">{{ t('admin.colNickname') }}</th><th scope="col">{{ t('admin.colEmail') }}</th>
        <th scope="col">{{ t('admin.colPermission') }}</th><th scope="col">{{ t('admin.colVerified') }}</th><th scope="col">{{ t('admin.colTotp') }}</th>
        <th scope="col">{{ t('admin.colPasskeys') }}</th>
        <th scope="col">{{ t('admin.colAlgo') }}</th><th scope="col">{{ t('admin.colCreated') }}</th><th scope="col"></th>
      </tr>
      <tr v-for="u in users" :key="u.id">
        <td class="muted">{{ u.id }}</td>
        <!-- inline edit: blur/enter commits, Esc reverts. Inputs render
             borderless until hover/focus (the dark filled boxes broke the
             row rhythm and clipped the email) -->
        <td><input class="cell-input" v-model="u.nickname" @blur="saveNickname(u)"
                   @keyup.escape="load()" /></td>
        <td><input class="cell-input cell-email" v-model="u.email" placeholder="—" @blur="saveEmail(u)"
                   @keyup.escape="load()" /></td>
        <td>
          <!-- SUPER_ADMIN (permission=2) has no select option on purpose
               (never grantable/demotable from the UI); render its label as a
               badge — an optionless select displayed as a blank dropdown. -->
          <span v-if="Number(u.permission) === 2" class="badge accent">{{ t('admin.perm2') }}</span>
          <select v-else class="cell-input cell-perm" :value="String(u.permission)" @change="changePermission(u, $event)"
                  :disabled="u.id === 1">
            <option value="-1">{{ t('admin.perm-1') }}</option>
            <option value="0">{{ t('admin.perm0') }}</option>
            <option value="1">{{ t('admin.perm1') }}</option>
          </select>
        </td>
        <td>
          <button class="veri-btn" :class="{ on: Number(u.emailVerified) }" @click="toggleVerified(u)">
            {{ Number(u.emailVerified) ? '✓' : '—' }}
          </button>
        </td>
        <td>
          <span v-if="u.totpEnabled" class="badge ok">✓</span>
          <span v-else class="muted">—</span>
        </td>
        <td>
          <span v-if="Number(u.passkeyCount) > 0" class="badge">{{ u.passkeyCount }}</span>
          <span v-else class="muted">—</span>
        </td>
        <td><span class="badge" :class="{ danger: (u.passwordAlgo || '').startsWith('legacy') }">{{ u.passwordAlgo }}</span></td>
        <td class="muted nowrap">{{ (u.createdAt || '').slice(0, 10) }}</td>
        <td class="nowrap">
          <button class="secondary" @click="adminResetPassword(u)">{{ t('admin.resetPw') }}</button>
          <button class="secondary" v-if="u.totpEnabled && u.id !== 1 && Number(u.permission) !== 2" @click="adminReset2FA(u)" style="margin-left: 8px;">{{ t('admin.reset2FA') }}</button>
          <button class="secondary" v-if="Number(u.passkeyCount) > 0 && u.id !== 1 && Number(u.permission) !== 2" @click="adminResetPasskeys(u)" style="margin-left: 8px;">{{ t('admin.resetPasskeys') }}</button>
          <button class="secondary danger-outline" v-if="u.id !== 1 && Number(u.permission) !== 2" @click="adminDeleteUser(u)" style="margin-left: 8px;">{{ t('admin.delete') }}</button>
        </td>
      </tr>
    </table>
    </div>
    <Pager :page="page" :pages="pageMax()" :total="total" @update:page="goPage" />
  </div>
</template>

<style scoped>
/* narrow viewports scroll via the global .table-scroll wrapper */
/* 10 columns since the M6 passkey column: percentage shares plus compact
   row buttons keep the whole table inside a 1280 laptop's admin card; below
   940px the wrapper scrolls instead of crushing inputs to two letters.
   (No table-layout: fixed — Chromium drops cell widths under fixed layout
   with width:100% here and falls back to equal columns.) */
.users-table { min-width: 940px; width: 100%; }
.users-table th:nth-child(1), .users-table td:nth-child(1) { width: 4%; }
.users-table th:nth-child(2), .users-table td:nth-child(2) { width: 11%; }
.users-table th:nth-child(3), .users-table td:nth-child(3) { width: 15%; }
.users-table th:nth-child(4), .users-table td:nth-child(4) { width: 11%; }
.users-table th:nth-child(5), .users-table td:nth-child(5) { width: 6%; text-align: center; }
.users-table th:nth-child(6), .users-table td:nth-child(6) { width: 7%; text-align: center; }
.users-table th:nth-child(7), .users-table td:nth-child(7) { width: 7%; text-align: center; }
.users-table th:nth-child(8), .users-table td:nth-child(8) { width: 9%; }
.users-table th:nth-child(9), .users-table td:nth-child(9) { width: 9%; }
.users-table th:nth-child(10), .users-table td:nth-child(10) { width: 21%; }
.users-table td:nth-child(10) { white-space: nowrap; }
.users-table td:nth-child(10) button { padding: 4px 8px; min-height: 32px; font-size: var(--fs-xs); }
.users-table td:nth-child(10) button + button { margin-left: 8px; }
.users-table .cell-input { padding: 4px; }
.nowrap { white-space: nowrap; }
/* inline edit: borderless until hover/focus — no more dark clipped boxes */
.cell-input {
  width: 100%; padding: 4px 8px; font-size: var(--fs-xs);
  background: transparent; border: 1px solid transparent; border-radius: var(--r-m);
  color: var(--text);
}
.cell-input:hover { border-color: var(--border); }
.cell-input:focus { border-color: var(--accent); background: var(--bg); outline: none; }
.cell-input:disabled { opacity: .55; cursor: not-allowed; }
.veri-btn {
  width: 36px; padding: 4px 0; font-size: var(--fs-xs);
  background: transparent; border: 1px solid var(--border); color: var(--muted);
}
.veri-btn.on { color: var(--ok); border-color: var(--ok)66; }
</style>
