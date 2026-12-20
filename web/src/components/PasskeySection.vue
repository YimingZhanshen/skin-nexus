<script setup>
// PasskeySection (M6): the passkey block on the profile page — list,
// register (behind a recent-password re-check), rename and remove. Rendered
// only when the operator enabled passkeys and the browser supports WebAuthn.
import { computed, inject, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api.js'
import { guard401 } from '../session.js'
import { confirmDialog, promptDialog } from '../dialog.js'
import { promptReauth } from '../reauth.js'
import { formatWhen } from '../format.js'
import { createPasskey, passkeySupported } from '../webauthn.js'

const { t } = useI18n()
const props = defineProps({
  me: { type: Object, default: null },
})
const siteConfig = inject('siteConfig', null)

const enabled = computed(() => !!(siteConfig && siteConfig.value && siteConfig.value.passkey_enabled) && passkeySupported())

const passkeys = ref([])
const loaded = ref(false)
const name = ref('')
const busy = ref(false)
const err = ref('')
const ok = ref('')

async function loadPasskeys() {
  err.value = ''
  try {
    const list = await api.passkeys()
    passkeys.value = Array.isArray(list) ? list : []
    loaded.value = true
  } catch (e) { if (!guard401(e)) err.value = e.message }
}

async function addPasskey() {
  if (busy.value) return
  err.value = ''; ok.value = ''
  busy.value = true
  try {
    let options
    try {
      options = await api.passkeyRegisterBegin(name.value.trim())
    } catch (e) {
      if (e.status === 403 && e.data && e.data.code === 'auth.reauth_required') {
        const confirmed = await promptReauth(!!(props.me && props.me.totp_enabled))
        if (!confirmed) return
        options = await api.passkeyRegisterBegin(name.value.trim())
      } else {
        throw e
      }
    }
    const attestation = await createPasskey(options)
    await api.passkeyRegisterFinish(attestation)
    name.value = ''
    await loadPasskeys()
    ok.value = t('security.passkey.added')
  } catch (e) {
    if (e && (e.name === 'NotAllowedError' || e.name === 'AbortError')) err.value = t('security.passkey.cancelled')
    else if (!guard401(e)) err.value = e.message
  } finally { busy.value = false }
}

async function renamePasskey(p) {
  if (busy.value) return
  const next = await promptDialog(t('security.passkey.renamePrompt', { name: p.name }), p.name)
  if (next === null) return
  const trimmed = next.trim()
  if (!trimmed || trimmed === p.name) return
  err.value = ''; ok.value = ''
  busy.value = true
  try {
    await api.passkeyRename(p.id, trimmed)
    await loadPasskeys()
    ok.value = t('security.passkey.renamed')
  } catch (e) { if (!guard401(e)) err.value = e.message }
  finally { busy.value = false }
}

async function removePasskey(p) {
  if (busy.value) return
  if (!(await confirmDialog(t('security.passkey.deleteConfirm', { name: p.name }), { danger: true }))) return
  err.value = ''; ok.value = ''
  busy.value = true
  try {
    await api.passkeyDelete(p.id)
    await loadPasskeys()
    ok.value = t('security.passkey.deleted')
  } catch (e) { if (!guard401(e)) err.value = e.message }
  finally { busy.value = false }
}

onMounted(() => { if (enabled.value) loadPasskeys() })
</script>

<template>
  <section v-if="enabled" class="security-section passkey-section">
    <h3>{{ t('security.passkey.title') }}</h3>
    <p class="field-hint">{{ t('security.passkey.hint') }}</p>
    <div class="error" role="alert" v-if="err">{{ err }}</div>
    <div class="success" role="status" v-if="ok">{{ ok }}</div>
    <ul v-if="passkeys.length" class="pk-list">
      <li v-for="p in passkeys" :key="p.id" class="pk-item">
        <div class="pk-meta">
          <strong>{{ p.name }}</strong>
          <span v-if="p.backup_state" class="badge ok pk-synced">{{ t('security.passkey.synced') }}</span>
          <span class="field-hint">{{ t('security.passkey.created', { when: formatWhen(p.created_at) }) }}</span>
          <span class="field-hint">{{ p.last_used_at ? t('security.passkey.lastUsed', { when: formatWhen(p.last_used_at) }) : t('security.passkey.neverUsed') }}</span>
        </div>
        <div class="row pk-actions">
          <button class="secondary" type="button" :disabled="busy" @click="renamePasskey(p)">{{ t('security.passkey.rename') }}</button>
          <button class="danger-outline" type="button" :disabled="busy" @click="removePasskey(p)">{{ t('security.passkey.delete') }}</button>
        </div>
      </li>
    </ul>
    <p v-else-if="loaded" class="muted">{{ t('security.passkey.none') }}</p>
    <div class="row pk-add">
      <label class="pk-name">
        <span class="sr-only">{{ t('security.passkey.namePlaceholder') }}</span>
        <input v-model="name" maxlength="64" :placeholder="t('security.passkey.namePlaceholder')" :disabled="busy" />
      </label>
      <button type="button" :disabled="busy" @click="addPasskey">{{ busy ? t('common.pleaseWait') : t('security.passkey.add') }}</button>
    </div>
  </section>
</template>

<style scoped>
.passkey-section { margin-top: 24px; }
.passkey-section h3 { font-size: var(--fs-s); margin: 20px 0 8px; color: var(--muted); font-weight: 600; }
.field-hint { display: block; margin-bottom: 8px; }
.pk-list { list-style: none; padding: 0; margin: 8px 0; display: flex; flex-direction: column; gap: 8px; }
.pk-item { display: flex; align-items: center; justify-content: space-between; gap: 12px; border: 1px solid var(--border); border-radius: var(--r-m); padding: 12px; }
.pk-meta { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.pk-meta .field-hint { margin-bottom: 0; }
.pk-synced { align-self: flex-start; }
.pk-actions { gap: 8px; }
.pk-add { margin-top: 8px; align-items: center; flex-wrap: wrap; }
.pk-name { flex: 1; min-width: 220px; max-width: 320px; }
.pk-name input { width: 100%; }
</style>
