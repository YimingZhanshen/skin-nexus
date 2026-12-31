<script setup>
// LoginCard.vue — the sign-in card, and the two ways out of a failed attempt:
// reset the password by mail, or read why the account cannot get in. Both are
// reachable logged out.
//
// The shared sign-in machinery (the one in-flight guard, the 429 countdown,
// the post-auth resume) is injected from the shell: only one card is ever on
// screen, so they are one state, not five copies.
//
// Two-factor step (M3): a password that belongs to a TOTP-enabled account
// answers `two_factor_required` instead of a session; the card swaps to a code
// field (authenticator or backup code) and posts it to /login/2fa with the
// scoped challenge cookie the server just set.
//
// Captcha (M4): when the site has one enabled, the widget sits above the
// submit row; a submit without a token only shows the hint (no request), and
// the widget is reset after every submit that was actually sent.
//
// Passkeys (M6): when the operator enabled them and the browser supports
// WebAuthn, a discoverable passkey sign-in button sits beside the password
// form. The assertion is a strong possession + user-verification proof, so
// the server skips the TOTP step on this path.
import { computed, inject, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../../api.js'
import { getPasskey, passkeySupported } from '../../webauthn.js'
import CaptchaWidget from '../CaptchaWidget.vue'
import ExternalAuthButtons from './ExternalAuthButtons.vue'
import PluginSlot from '../plugin/PluginSlot.vue'

const { t, te, locale } = useI18n()
const auth = inject('authState')
const goto = inject('gotoView')
const {
  user, busy: authBusy, err: authErr, locked, waitText, startWait, finishAuth,
  setSessionUser, refreshMe, mailEnabled, forgotSent, siteConf,
} = auth

const identifier = ref('')
const password = ref('')
const step = ref('login') // 'login' | '2fa'
const code = ref('')
const backupMode = ref(false)
const captchaRef = ref(null)
const captchaCfg = computed(() => (siteConf.value && siteConf.value.captcha) || null)
const externalProviders = computed(() => {
  const list = siteConf.value && siteConf.value.external_providers
  return Array.isArray(list) ? list : []
})
const extBusy = ref('')
const pkBusy = ref(false)
const passkeyOn = computed(() => !!(siteConf.value && siteConf.value.passkey_enabled) && passkeySupported())

// Only resume a logged-out page that is not the auth card itself; passing
// /login or /register as next would just bounce the player back here.
function extNext() {
  if (location.pathname === '/login' || location.pathname === '/register') return ''
  return location.pathname + location.search
}

async function startExternal(p) {
  if (extBusy.value || authBusy.value || locked.value) return
  authErr.value = ''
  extBusy.value = `${p.plugin}/${p.provider}`
  try {
    const res = await api.externalStart(p.plugin, p.provider, { intent: 'login', next: extNext() })
    if (res && res.redirect_url) {
      location.assign(res.redirect_url)
      return
    }
    authErr.value = t('auth.externalFailedErr')
  } catch (e) {
    authErr.value = e.message
  } finally {
    extBusy.value = ''
  }
}

// Callback failures land here as ?ext_error=<code>; a TOTP account lands on
// ?twofa=1 with the scoped skin_2fa challenge cookie. Both are consumed once
// and stripped from the address bar (next must survive for finishAuth).
onMounted(() => {
  const q = new URLSearchParams(location.search)
  const extErr = q.get('ext_error')
  if (extErr) {
    const key = `errors.${extErr}`
    authErr.value = te(key) ? t(key) : t('auth.externalFailedErr')
  }
  if (q.get('twofa') === '1') {
    step.value = '2fa'
    code.value = ''
    backupMode.value = false
  }
  if (extErr || q.has('twofa')) {
    q.delete('ext_error')
    q.delete('twofa')
    const s = q.toString()
    history.replaceState(history.state, '', location.pathname + (s ? `?${s}` : '') + location.hash)
  }
})

async function afterLogin() {
  // New backends return `permission` on login; fall back to /me only for
  // older servers (saves one RTT on every login) — and for a blocked
  // account, which needs the address the screen has to name. login answers
  // with id/nickname/permission only, so without this the gate's own page
  // would read "the link is on its way to" and then nothing.
  if (user.value && (user.value.permission === undefined || user.value.verifyRequired)) {
    // A failed /me keeps the login payload on transient errors; a 401 clears
    // it and notifies the shell through refreshMe.
    await refreshMe()
  }
}

function loginFailed(e) {
  // A lockout answers with the seconds left in the body: without it the
  // player only learns "too many attempts" and keeps clicking, which is how
  // a typo turns into being shut out for fifteen minutes.
  if (e.status === 429 && e.data && e.data.retry_after_seconds > 0) {
    startWait(Number(e.data.retry_after_seconds))
  } else {
    authErr.value = e.message
  }
}

async function doLogin() {
  authErr.value = ''
  if (locked.value) return
  authBusy.value = true
  let captchaToken = ''
  let sent = false
  try {
    if (captchaCfg.value) {
      captchaToken = (await (captchaRef.value ? captchaRef.value.getToken() : '')) || ''
      if (!captchaToken) {
        authErr.value = t('auth.captchaRequiredErr')
        return
      }
    }
    sent = true
    const res = await api.login(identifier.value, password.value, captchaToken)
    if (res && res.two_factor_required) {
      // No session yet: the scoped challenge cookie is the only credential.
      code.value = ''
      backupMode.value = false
      authErr.value = ''
      step.value = '2fa'
      return
    }
    setSessionUser(res)
    await afterLogin()
  } catch (e) {
    loginFailed(e)
    return
  } finally {
    authBusy.value = false
    // One token per submit: a failed or 2FA-pending attempt needs a fresh one.
    if (sent && captchaCfg.value && captchaRef.value) captchaRef.value.reset()
  }
  if (!user.value) return
  finishAuth()
}

async function doLogin2FA() {
  authErr.value = ''
  if (locked.value) return
  authBusy.value = true
  try {
    const res = await api.login2fa(code.value.trim())
    setSessionUser(res)
    step.value = 'login'
    code.value = ''
    await afterLogin()
  } catch (e) {
    if (e.data && e.data.code === 'totp.challenge_invalid') {
      // The prompt expired or was burnt: back to the password step with the
      // server's explanation, so signing in again is the obvious next move.
      step.value = 'login'
      backupMode.value = false
      authErr.value = e.message
    } else {
      loginFailed(e)
    }
    return
  } finally { authBusy.value = false }
  if (!user.value) return
  finishAuth()
}

function backToLogin() {
  step.value = 'login'
  code.value = ''
  backupMode.value = false
  authErr.value = ''
}

async function doPasskeyLogin() {
  if (pkBusy.value || authBusy.value || locked.value || extBusy.value) return
  authErr.value = ''
  pkBusy.value = true
  try {
    const options = await api.loginPasskeyBegin()
    const assertion = await getPasskey(options)
    const res = await api.loginPasskeyFinish(assertion)
    setSessionUser(res)
    await afterLogin()
  } catch (e) {
    // A dismissed browser prompt rejects with NotAllowedError/AbortError; the
    // server's own failures already carry a translated message.
    if (e && (e.name === 'NotAllowedError' || e.name === 'AbortError')) {
      authErr.value = t('auth.passkeyFailedErr')
    } else {
      loginFailed(e)
    }
    return
  } finally {
    pkBusy.value = false
  }
  if (!user.value) return
  finishAuth()
}
</script>

<template>
  <div class="card">
    <template v-if="step === 'login'">
      <h2>{{ t('auth.loginTitle') }}</h2>
      <label for="f-identifier">{{ t('auth.identifier') }}</label>
      <input id="f-identifier" v-model="identifier" autocomplete="username" />
      <label for="f-password">{{ t('auth.password') }}</label>
      <input id="f-password" v-model="password" type="password" autocomplete="current-password" @keyup.enter="doLogin" />
      <!-- The two ways out of a failed sign-in: reset the password by mail, or
           read why the account cannot get in. Both are reachable logged out. -->
      <div class="row auth-links" style="margin-top: 8px; justify-content: space-between;">
        <a href="/help" class="muted" @click.prevent="goto('help')">{{ t('nav.help') }}</a>
        <a href="/forgot-password" class="muted" v-if="mailEnabled" @click.prevent="forgotSent = false; goto('forgot')">{{ t('auth.forgotLink') }}</a>
      </div>
      <ExternalAuthButtons
        :providers="externalProviders"
        :disabled="authBusy || locked || !!extBusy || pkBusy"
        :busy-key="extBusy"
        @start="startExternal"
      />
      <div v-if="passkeyOn" class="row" style="margin-top: 8px;">
        <button type="button" class="secondary" :disabled="authBusy || locked || pkBusy || !!extBusy" @click="doPasskeyLogin">
          {{ pkBusy ? t('common.pleaseWait') : t('auth.passkeySignIn') }}
        </button>
      </div>
      <CaptchaWidget v-if="captchaCfg" ref="captchaRef"
                     :key="captchaCfg.provider + '|' + captchaCfg.site_key + '|' + captchaCfg.invisible"
                     :provider="captchaCfg.provider" :site-key="captchaCfg.site_key"
                     :invisible="!!captchaCfg.invisible" :lang="locale" />
      <div class="error" role="alert" v-if="authErr || locked">{{ locked ? waitText() : authErr }}</div>
      <div class="row" style="margin-top: 16px;">
        <button :disabled="authBusy || locked || pkBusy" @click="doLogin">{{ authBusy ? t('common.pleaseWait') : t('common.login') }}</button>
        <button class="secondary" @click="goto('register')">{{ t('common.register') }}</button>
      </div>
    </template>
    <template v-else>
      <h2>{{ t('auth.twoFactorTitle') }}</h2>
      <p class="muted">{{ t('auth.twoFactorPrompt') }}</p>
      <label for="f-2fa-code">{{ backupMode ? t('auth.twoFactorBackupCode') : t('auth.twoFactorCode') }}</label>
      <input
        id="f-2fa-code"
        v-model="code"
        :inputmode="backupMode ? 'text' : 'numeric'"
        autocomplete="one-time-code"
        autocapitalize="characters"
        spellcheck="false"
        @keyup.enter="doLogin2FA"
      />
      <div class="row auth-links" style="margin-top: 8px; justify-content: space-between;">
        <a href="#" class="muted" @click.prevent="backupMode = !backupMode; code = ''; authErr = ''">{{ backupMode ? t('auth.twoFactorUseTotp') : t('auth.twoFactorUseBackup') }}</a>
        <a href="#" class="muted" @click.prevent="backToLogin">{{ t('auth.twoFactorBack') }}</a>
      </div>
      <div class="error" role="alert" v-if="authErr || locked">{{ locked ? waitText() : authErr }}</div>
      <div class="row" style="margin-top: 16px;">
        <button :disabled="authBusy || locked" @click="doLogin2FA">{{ authBusy ? t('common.pleaseWait') : t('auth.twoFactorSubmit') }}</button>
      </div>
    </template>
    <PluginSlot slot="auth.login.after" />
  </div>
</template>
