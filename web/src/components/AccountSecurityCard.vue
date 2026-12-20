<script setup>
// AccountSecurityCard (M3): the "account security" block on the profile page —
// TOTP enrollment (QR + one-time backup codes), backup-code regeneration /
// disable behind a password re-check, and the login-device list.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import QRCode from 'qrcode'
import { api } from '../api.js'
import { guard401 } from '../session.js'
import { confirmDialog } from '../dialog.js'
import { formatWhen } from '../format.js'

const props = defineProps({
  me: { type: Object, default: null },
})
const emit = defineEmits(['refresh'])

const { t } = useI18n()

const twoFA = computed(() => !!(props.me && props.me.totp_enabled))
const backupLeft = computed(() => Number(props.me && props.me.backup_codes_left) || 0)

const err = ref('')
const ok = ref('')
const busy = ref(false)

// enrollment: idle -> password -> confirm; backup codes show in `codes` once
const step = ref('idle')
const enrollPw = ref('')
const enrollSecret = ref('')
const enrollCode = ref('')
const qrDataUrl = ref('')
const codes = ref([])
const codesKind = ref('') // 'enabled' | 'regen' — which message to show after saving
const copied = ref(false)
let copyTimer = null

function resetFlow() {
  step.value = 'idle'
  enrollPw.value = ''
  enrollSecret.value = ''
  enrollCode.value = ''
  qrDataUrl.value = ''
}

function startEnable() {
  err.value = ''; ok.value = ''
  codes.value = []
  codesKind.value = ''
  resetFlow()
  step.value = 'password'
}

async function submitSetup() {
  if (busy.value) return
  err.value = ''; ok.value = ''
  busy.value = true
  try {
    const r = await api.totpSetup(enrollPw.value)
    enrollPw.value = ''
    enrollSecret.value = r.secret || ''
    enrollCode.value = ''
    try {
      qrDataUrl.value = await QRCode.toDataURL(r.otpauth_uri, {
        width: 200,
        margin: 1,
        color: { dark: '#000000', light: '#ffffff' },
      })
    } catch { qrDataUrl.value = '' }
    step.value = 'confirm'
  } catch (e) { if (!guard401(e)) err.value = e.message }
  finally { busy.value = false }
}

async function submitEnable() {
  if (busy.value) return
  err.value = ''; ok.value = ''
  busy.value = true
  try {
    const r = await api.totpEnable(enrollCode.value.trim())
    codesKind.value = 'enabled'
    codes.value = (r && r.backup_codes) || []
    resetFlow()
    emit('refresh')
  } catch (e) { if (!guard401(e)) err.value = e.message }
  finally { busy.value = false }
}

async function copySecret() {
  try {
    await navigator.clipboard.writeText(enrollSecret.value)
    copied.value = true
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = false }, 2000)
  } catch { err.value = t('security.copyFailed') }
}

function dismissCodes() {
  codes.value = []
  ok.value = codesKind.value === 'regen' ? t('security.regenOk') : t('security.enabledOk')
  codesKind.value = ''
}

// Password re-check for the two destructive two-factor actions.
const pwAction = ref('') // '' | 'disable' | 'regen'
const actionPw = ref('')

function openAction(kind) {
  err.value = ''; ok.value = ''
  pwAction.value = kind
  actionPw.value = ''
}
function cancelAction() { pwAction.value = ''; actionPw.value = '' }

async function submitAction() {
  if (busy.value || !pwAction.value) return
  err.value = ''; ok.value = ''
  busy.value = true
  try {
    if (pwAction.value === 'disable') {
      await api.totpDisable(actionPw.value)
      pwAction.value = ''; actionPw.value = ''
      codes.value = []; codesKind.value = ''
      ok.value = t('security.disabledOk')
      emit('refresh')
    } else if (pwAction.value === 'regen') {
      const r = await api.totpBackupCodes(actionPw.value)
      pwAction.value = ''; actionPw.value = ''
      codesKind.value = 'regen'
      codes.value = (r && r.backup_codes) || []
      emit('refresh')
    }
  } catch (e) { if (!guard401(e)) err.value = e.message }
  finally { busy.value = false }
}

// Login devices
const sessions = ref([])
const sessionsLoaded = ref(false)
const sessErr = ref('')
const sessOk = ref('')
const sessBusy = ref(false)
const otherCount = computed(() => sessions.value.filter((s) => !s.current).length)

async function loadSessions() {
  sessErr.value = ''
  try {
    const list = await api.sessions()
    sessions.value = Array.isArray(list) ? list : []
    sessionsLoaded.value = true
  } catch (e) { if (!guard401(e)) sessErr.value = e.message }
}

async function revokeOne(s) {
  if (sessBusy.value) return
  if (!(await confirmDialog(t('security.revokeConfirm'), { danger: true }))) return
  sessBusy.value = true; sessErr.value = ''; sessOk.value = ''
  try {
    await api.revokeSession(s.id)
    await loadSessions()
  } catch (e) { if (!guard401(e)) sessErr.value = e.message }
  finally { sessBusy.value = false }
}

async function revokeOthers() {
  if (sessBusy.value) return
  if (!(await confirmDialog(t('security.revokeOthersConfirm'), { danger: true }))) return
  sessBusy.value = true; sessErr.value = ''; sessOk.value = ''
  try {
    const r = await api.revokeOtherSessions()
    sessOk.value = t('security.revokedOthers', { n: (r && r.revoked) || 0 })
    await loadSessions()
  } catch (e) { if (!guard401(e)) sessErr.value = e.message }
  finally { sessBusy.value = false }
}

onMounted(loadSessions)
onBeforeUnmount(() => clearTimeout(copyTimer))
</script>

<template>
  <section class="security-section">
    <h3>{{ t('security.twoFactor') }}
      <span v-if="me" class="badge" :class="twoFA ? 'ok' : ''">{{ twoFA ? t('security.twoFactorOn') : t('security.twoFactorOff') }}</span>
    </h3>
    <p class="field-hint">{{ t('security.twoFactorIntro') }}</p>
    <div class="error" role="alert" v-if="err">{{ err }}</div>
    <div class="success" role="status" v-if="ok">{{ ok }}</div>

    <!-- one-time backup codes -->
    <div v-if="codes.length" class="codes-box">
      <strong>{{ t('security.backupTitle') }}</strong>
      <p class="field-hint">{{ t('security.backupHint') }}</p>
      <ul class="codes-grid">
        <li v-for="c in codes" :key="c"><code>{{ c }}</code></li>
      </ul>
      <button @click="dismissCodes">{{ t('security.backupSaved') }}</button>
    </div>

    <!-- idle -->
    <template v-else-if="step === 'idle'">
      <template v-if="twoFA">
        <p class="muted">{{ t('security.backupLeft', { n: backupLeft }) }}</p>
        <div class="row" v-if="!pwAction">
          <button class="secondary" :disabled="busy" @click="openAction('regen')">{{ t('security.regen') }}</button>
          <button class="danger-outline" :disabled="busy" @click="openAction('disable')">{{ t('security.disable') }}</button>
        </div>
        <div v-else class="confirm-row">
          <span>{{ pwAction === 'disable' ? t('security.disableConfirm') : t('security.regenConfirm') }}</span>
          <div class="row">
            <input v-model="actionPw" type="password" autocomplete="current-password" :placeholder="t('security.passwordPlaceholder')" @keyup.enter="submitAction" />
            <button :disabled="busy" @click="submitAction">{{ t('security.continue') }}</button>
            <button class="secondary" :disabled="busy" @click="cancelAction">{{ t('security.cancel') }}</button>
          </div>
        </div>
      </template>
      <button v-else @click="startEnable">{{ t('security.enable') }}</button>
    </template>

    <!-- enrollment step 1: password -->
    <template v-else-if="step === 'password'">
      <span class="field-hint">{{ t('security.passwordPrompt') }}</span>
      <div class="row" style="margin-top: 6px;">
        <input v-model="enrollPw" type="password" autocomplete="current-password" :placeholder="t('security.passwordPlaceholder')" @keyup.enter="submitSetup" />
        <button :disabled="busy" @click="submitSetup">{{ t('security.continue') }}</button>
        <button class="secondary" :disabled="busy" @click="resetFlow">{{ t('security.cancel') }}</button>
      </div>
    </template>

    <!-- enrollment step 2: QR + setup key + first code -->
    <template v-else-if="step === 'confirm'">
      <p class="field-hint">{{ t('security.scanHint') }}</p>
      <div class="enroll">
        <img v-if="qrDataUrl" :src="qrDataUrl" :alt="t('security.qrAlt')" width="200" height="200" class="qr" />
        <div class="enroll-side">
          <span class="field-hint">{{ t('security.secretLabel') }}</span>
          <div class="row secret-row">
            <code class="secret">{{ enrollSecret }}</code>
            <button class="secondary" @click="copySecret">{{ copied ? t('security.copied') : t('security.copy') }}</button>
          </div>
          <label class="fld">{{ t('security.codeLabel') }}
            <input v-model="enrollCode" inputmode="numeric" autocomplete="one-time-code" maxlength="6" @keyup.enter="submitEnable" />
          </label>
          <div class="row">
            <button :disabled="busy" @click="submitEnable">{{ t('security.confirmEnable') }}</button>
            <button class="secondary" :disabled="busy" @click="resetFlow">{{ t('security.cancel') }}</button>
          </div>
        </div>
      </div>
    </template>

    <!-- login devices -->
    <h3 class="devices-title">{{ t('security.devices') }}</h3>
    <p class="field-hint">{{ t('security.devicesHint') }}</p>
    <div class="error" role="alert" v-if="sessErr">{{ sessErr }}</div>
    <div class="success" role="status" v-if="sessOk">{{ sessOk }}</div>
    <div class="row" style="margin-bottom: 8px;">
      <button class="secondary" :disabled="sessBusy || otherCount === 0" @click="revokeOthers">{{ t('security.revokeOthers') }}</button>
    </div>
    <div class="table-wrap" v-if="sessions.length">
      <table class="sess-table">
        <caption class="sr-only">{{ t('security.devices') }}</caption>
        <thead>
          <tr>
            <th scope="col">{{ t('security.deviceAgent') }}</th>
            <th scope="col">{{ t('security.deviceIP') }}</th>
            <th scope="col">{{ t('security.deviceCreated') }}</th>
            <th scope="col">{{ t('security.deviceLastAuth') }}</th>
            <th scope="col"><span class="sr-only">{{ t('security.actions') }}</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="s in sessions" :key="s.id">
            <td class="ua-cell" :title="s.user_agent || ''">
              <span class="ua-text">{{ s.user_agent || '—' }}</span>
              <span v-if="s.current" class="badge ok">{{ t('security.current') }}</span>
            </td>
            <td>{{ s.ip || '—' }}</td>
            <td>{{ formatWhen(s.created_at) }}</td>
            <td>{{ s.last_auth_at ? formatWhen(s.last_auth_at) : '—' }}</td>
            <td class="act">
              <button v-if="!s.current" class="secondary" :disabled="sessBusy" @click="revokeOne(s)">{{ t('security.revoke') }}</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else-if="sessionsLoaded" class="muted">{{ t('security.noDevices') }}</p>
  </section>
</template>

<style scoped>
.security-section { margin-top: 24px; }
.security-section h3 { font-size: var(--fs-s); margin: 20px 0 8px; color: var(--muted); font-weight: 600; display: flex; align-items: center; gap: 8px; }
.security-section h3.devices-title { margin-top: 28px; }
.field-hint { display: block; margin-bottom: 8px; }
.codes-box { border: 1px solid var(--border); border-radius: var(--r-m); padding: 14px; margin: 8px 0 4px; }
.codes-grid { list-style: none; padding: 0; margin: 10px 0 12px; display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 6px 12px; }
.codes-grid li { border: 1px dashed var(--border); border-radius: 6px; padding: 4px 8px; text-align: center; }
.codes-grid code { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: var(--fs-s); letter-spacing: 0.5px; }
.confirm-row { display: flex; flex-direction: column; gap: 8px; }
.confirm-row > span { font-size: var(--fs-s); }
.enroll { display: flex; gap: 18px; flex-wrap: wrap; align-items: flex-start; margin-top: 6px; }
.qr { border: 1px solid var(--border); border-radius: var(--r-m); background: #fff; padding: 6px; image-rendering: pixelated; }
.enroll-side { flex: 1; min-width: 240px; display: flex; flex-direction: column; gap: 8px; }
.secret-row { align-items: center; }
.secret { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: var(--fs-s); background: var(--panel); border: 1px solid var(--border); border-radius: 6px; padding: 4px 8px; word-break: break-all; }
.fld { display: flex; flex-direction: column; gap: 4px; font-size: var(--fs-xs); color: var(--muted); }
.table-wrap { overflow-x: auto; }
.sess-table { width: 100%; border-collapse: collapse; font-size: var(--fs-xs); }
.sess-table th, .sess-table td { text-align: left; padding: 6px 8px; border-bottom: 1px solid var(--border); vertical-align: middle; }
.sess-table th { color: var(--muted); font-weight: 600; white-space: nowrap; }
.ua-cell { max-width: 320px; }
.ua-text { display: inline-block; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; vertical-align: middle; }
.ua-cell .badge { margin-left: 6px; vertical-align: middle; }
.act { text-align: right; white-space: nowrap; }
</style>
