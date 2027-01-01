<script setup>
// ModalHost is the one dialog the whole app shares (see dialog.js). It lives
// beside ToastHub in the shell so any page — including the plugin bridge's
// proxied confirmations — can ask a question without re-implementing a focus
// trap. DialogPanel owns the mechanics; this file owns the three shapes.
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import DialogPanel from './DialogPanel.vue'
import { dialogState, resolveDialog } from '../dialog.js'

const { t } = useI18n()
const field = ref(null)
const missing = ref(false)
// 框里的字单独存一份：missing 一变就会重渲染，直接绑 dialogState.value 会把刚打的字换回初始值
const typed = ref('')
watch(() => dialogState.open, (on) => { if (on) typed.value = dialogState.value }, { flush: 'sync', immediate: true })
let handlingClose = false

const isPrompt = computed(() => dialogState.kind === 'prompt')
const isAlert = computed(() => dialogState.kind === 'alert')
const okText = computed(() => (isAlert.value ? t('common.close') : t('common.confirm')))

function close(result) {
  if (handlingClose) return
  handlingClose = true
  resolveDialog(result)
}
function onType(e) {
  typed.value = e.target.value
  missing.value = false
}
function dismiss() { close(isPrompt.value ? null : false) }
function accept() {
  if (isPrompt.value && dialogState.required && !String(field.value ? field.value.value : '').trim()) {
    missing.value = true
    if (field.value) field.value.focus()
    return
  }
  close(isPrompt.value ? String(field.value ? field.value.value : '') : true)
}
function onOpened() {
  handlingClose = false
  missing.value = false
  if (isPrompt.value && field.value) { field.value.focus(); field.value.select() }
}
</script>

<template>
  <DialogPanel
    :open="dialogState.open"
    :title="dialogState.title"
    :label="dialogState.message"
    :ok-text="okText"
    :show-cancel="!isAlert"
    :danger="dialogState.danger"
    @ok="accept"
    @cancel="dismiss"
    @opened="onOpened"
  >
    <p class="dialog-message">{{ dialogState.message }}</p>
    <input
      v-if="isPrompt"
      ref="field"
      class="dialog-field"
      :value="typed"
      :aria-label="dialogState.message"
      :aria-invalid="missing ? 'true' : undefined"
      @input="onType"
      @keyup.enter="accept"
    />
    <p v-if="missing" class="error" role="alert">{{ t('common.required') }}</p>
  </DialogPanel>
</template>

<style scoped>
.dialog-message { margin: 0; font-size: var(--fs-s); line-height: 1.6; }
.dialog-field { width: 100%; margin-top: 12px; }
</style>
