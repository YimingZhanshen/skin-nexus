<script setup>
// ReauthDialog — the password (+ TOTP code) re-check a sensitive action asks
// for when the server answers auth.reauth_required. Mounted once beside
// ModalHost; opened through promptReauth() in ../reauth.js.
import { nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import DialogPanel from './DialogPanel.vue'
import { reauthState, resolveReauth, submitReauth } from '../reauth.js'

const { t } = useI18n()
const pwInput = ref(null)
const password = ref('')
const code = ref('')
const busy = ref(false)
const err = ref('')

function focusFirst() {
  nextTick(() => { if (pwInput.value) pwInput.value.focus() })
}

async function submit() {
  if (busy.value) return
  err.value = ''
  if (!password.value) {
    err.value = t('security.passwordPrompt')
    return
  }
  busy.value = true
  try {
    await submitReauth(password.value, code.value.trim())
    password.value = ''
    code.value = ''
    resolveReauth(true)
  } catch (e) {
    err.value = e.message
  } finally { busy.value = false }
}

function cancel() {
  password.value = ''
  code.value = ''
  err.value = ''
  resolveReauth(false)
}
</script>

<template>
  <DialogPanel
    :open="reauthState.open"
    :title="t('security.reauthTitle')"
    :ok-text="busy ? t('common.pleaseWait') : t('security.continue')"
    :danger="false"
    @ok="submit"
    @cancel="cancel"
    @opened="focusFirst"
  >
    <p class="dialog-message">{{ t('security.reauthPrompt') }}</p>
    <label class="reauth-field">{{ t('security.passwordPlaceholder') }}
      <input ref="pwInput" v-model="password" type="password" autocomplete="current-password" @keyup.enter="submit" />
    </label>
    <label v-if="reauthState.totpEnabled" class="reauth-field">{{ t('security.reauthCode') }}
      <input v-model="code" inputmode="numeric" autocomplete="one-time-code" @keyup.enter="submit" />
    </label>
    <div class="error" role="alert" v-if="err">{{ err }}</div>
  </DialogPanel>
</template>

<style scoped>
.dialog-message { margin: 0; font-size: var(--fs-s); line-height: 1.6; }
.reauth-field { display: block; margin-top: 10px; font-size: var(--fs-xs); color: var(--muted); }
.reauth-field input { width: 100%; margin-top: 4px; }
</style>
