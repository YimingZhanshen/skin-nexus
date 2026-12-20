<script setup>
// ExternalAuthButtons.vue — third-party sign-in buttons (M5). The providers
// come from site-config (enabled login:provider plugins); the core owns the
// whole round-trip, so a click only asks the server for the authorize URL.
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

defineProps({
  providers: { type: Array, default: () => [] },
  disabled: { type: Boolean, default: false },
  busyKey: { type: String, default: '' },
})
const emit = defineEmits(['start'])

const keyOf = (p) => `${p.plugin}/${p.provider}`
const labelOf = (p) => p.label || p.provider || p.plugin
</script>

<template>
  <div v-if="providers.length" class="ext-auth">
    <div class="ext-auth-sep" aria-hidden="true"><span>{{ t('auth.externalOr') }}</span></div>
    <div class="row ext-auth-row">
      <button
        v-for="p in providers"
        :key="keyOf(p)"
        type="button"
        class="secondary"
        :disabled="disabled || busyKey === keyOf(p)"
        @click="emit('start', p)"
      >{{ t('auth.externalSignIn', { label: labelOf(p) }) }}</button>
    </div>
  </div>
</template>

<style scoped>
.ext-auth { margin-top: 16px; }
.ext-auth-sep { display: flex; align-items: center; gap: 8px; color: var(--muted); font-size: var(--fs-xs); margin-bottom: 8px; }
.ext-auth-sep::before, .ext-auth-sep::after { content: ''; flex: 1; border-top: 1px solid var(--border); }
.ext-auth-row { flex-wrap: wrap; gap: 8px; }
</style>
