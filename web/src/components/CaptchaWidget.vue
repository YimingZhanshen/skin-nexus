<script setup>
// CaptchaWidget.vue — one provider's explicit captcha widget (M4).
//
// Props name the saved provider configuration (site-config.captcha); the
// widget loads the provider script on demand, renders into its own container
// and emits the solved token. reset() clears the token and re-arms the widget
// (every submit needs a fresh token); getToken() resolves the token to send —
// for invisible reCAPTCHA it triggers execute() and waits for the callback.
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { captchaProviderName, loadCaptchaScript } from '../captcha.js'

const { t } = useI18n()
const props = defineProps({
  provider: { type: String, required: true },
  siteKey: { type: String, required: true },
  invisible: { type: Boolean, default: false },
  lang: { type: String, default: '' },
  theme: { type: String, default: 'auto' },
})
const emit = defineEmits(['update:token'])

const mount = ref(null)
const loading = ref(false)
const loadError = ref(false)
const providerName = computed(() => captchaProviderName(props.provider))

let token = ''
let widgetId = null
let api = null
let disposed = false
let generation = 0
let waiters = []

function isInvisible() {
  return props.provider === 'recaptcha' && props.invisible
}

function emitToken(next) {
  token = next || ''
  emit('update:token', token)
  if (token) {
    const ws = waiters
    waiters = []
    ws.forEach((resolve) => resolve(token))
  }
}

function teardown() {
  if (widgetId !== null && api) {
    try {
      if ((props.provider === 'turnstile' || props.provider === 'hcaptcha') && typeof api.remove === 'function') api.remove(widgetId)
      else if (typeof api.reset === 'function') api.reset(widgetId)
    } catch { /* the old widget goes away with its container */ }
  }
  widgetId = null
  if (mount.value) mount.value.innerHTML = ''
}

async function init() {
  const mine = ++generation
  loadError.value = false
  loading.value = true
  teardown()
  emitToken('')
  try {
    const ready = await loadCaptchaScript(props.provider, props.lang)
    if (disposed || mine !== generation) return
    if (props.provider === 'recaptcha' && typeof ready.ready === 'function') {
      await new Promise((resolve) => ready.ready(resolve))
      if (disposed || mine !== generation) return
    }
    const el = mount.value
    if (!el) return
    const onToken = (tok) => { if (!disposed && mine === generation) emitToken(tok) }
    const onClear = () => { if (!disposed && mine === generation) emitToken('') }
    const onError = () => { if (!disposed && mine === generation) emitToken('') }
    if (props.provider === 'turnstile') {
      widgetId = ready.render(el, {
        sitekey: props.siteKey,
        theme: props.theme || 'auto',
        language: props.lang || undefined,
        callback: onToken,
        'expired-callback': onClear,
        'error-callback': onError,
        'timeout-callback': onClear,
      })
    } else if (props.provider === 'hcaptcha') {
      widgetId = ready.render(el, {
        sitekey: props.siteKey,
        theme: props.theme || undefined,
        callback: onToken,
        'expired-callback': onClear,
        'error-callback': onError,
      })
    } else {
      const params = {
        sitekey: props.siteKey,
        theme: props.theme || 'light',
        callback: onToken,
        'expired-callback': onClear,
        'error-callback': onError,
      }
      if (isInvisible()) params.size = 'invisible'
      widgetId = ready.render(el, params)
    }
    api = ready
  } catch {
    if (disposed || mine !== generation) return
    loadError.value = true
  } finally {
    if (mine === generation) loading.value = false
  }
}

function reset() {
  emitToken('')
  if (widgetId === null || !api) return
  try {
    if (typeof api.reset === 'function') api.reset(widgetId)
  } catch { /* widget gone with the card */ }
}

function getToken() {
  if (token) return Promise.resolve(token)
  if (!isInvisible() || widgetId === null || !api || typeof api.execute !== 'function') {
    return Promise.resolve('')
  }
  return new Promise((resolve) => {
    const done = (tok) => {
      clearTimeout(timer)
      waiters = waiters.filter((w) => w !== done)
      resolve(tok || '')
    }
    const timer = setTimeout(() => done(''), 30000)
    waiters.push(done)
    try {
      const maybe = api.execute(widgetId)
      if (maybe && typeof maybe.then === 'function') {
        maybe.then((tok) => { if (tok) { waiters = waiters.filter((w) => w !== done); clearTimeout(timer); emitToken(tok) } }).catch(() => {})
      }
    } catch { done('') }
  })
}

watch(() => [props.provider, props.siteKey, props.invisible, props.lang], () => { if (!disposed) init() })
onMounted(init)
onBeforeUnmount(() => {
  disposed = true
  generation++
  teardown()
  const ws = waiters
  waiters = []
  ws.forEach((resolve) => resolve(''))
})
defineExpose({ getToken, reset })
</script>

<template>
  <div class="captcha-widget">
    <div ref="mount" class="captcha-mount"></div>
    <p v-if="loading && !loadError" class="muted captcha-status" role="status">{{ t('auth.captchaLoading') }}</p>
    <div v-if="loadError" class="captcha-error" role="alert">
      <span class="error">{{ t('auth.captchaLoadFailed', { provider: providerName }) }}</span>
      <button type="button" class="secondary" @click="init">{{ t('common.retry') }}</button>
    </div>
  </div>
</template>

<style scoped>
.captcha-widget { margin: 12px 0; }
.captcha-status { margin: 4px 0 0; font-size: var(--fs-xs); }
.captcha-error { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.captcha-error .error { margin-top: 0; }
</style>
