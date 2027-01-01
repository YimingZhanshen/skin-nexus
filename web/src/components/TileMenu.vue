<script setup>
// TileMenu.vue — 格子右上角的「更多」。用原生 details：键盘能开能关，不用脚本也能展开。
// 点外面、按 Esc、选中一项都会收起；同一页同时只开一个。
import { onBeforeUnmount, onMounted, ref } from 'vue'

defineProps({ label: { type: String, required: true } })
const box = ref(null)

function shut(back) {
  if (!box.value || !box.value.open) return
  box.value.open = false
  if (back) box.value.querySelector('summary').focus()
}
const outside = (e) => { if (box.value && !box.value.contains(e.target)) shut(false) }
onMounted(() => document.addEventListener('pointerdown', outside))
onBeforeUnmount(() => document.removeEventListener('pointerdown', outside))
</script>

<template>
  <details ref="box" class="tile-menu" @keydown.esc.stop="shut(true)">
    <summary :aria-label="label" :title="label">
      <svg viewBox="0 0 24 24" width="20" height="20" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="2" /><circle cx="12" cy="12" r="2" /><circle cx="19" cy="12" r="2" /></svg>
    </summary>
    <div class="tile-menu-list" @click="shut(true)"><slot /></div>
  </details>
</template>

<style scoped>
.tile-menu { position: absolute; z-index: 2; top: 4px; right: 4px; }
summary {
  display: grid; place-items: center; width: 32px; height: 32px; border-radius: var(--r-s); color: var(--muted); cursor: pointer; list-style: none;
}
summary::-webkit-details-marker { display: none; }
summary:hover, .tile-menu[open] summary { background: var(--glass-solid); color: var(--moon); }
.tile-menu-list {
  position: absolute; top: 36px; right: 0; min-width: 136px; padding: 4px; border-radius: var(--r-s);
  background: var(--panel); border: 1px solid var(--line-strong); box-shadow: var(--shadow-lift);
}
.tile-menu-list :deep(button) {
  display: block; width: 100%; min-height: 36px; padding: 0 12px; border: 0; border-radius: 8px; background: none; color: var(--moon); text-align: left; white-space: nowrap;
}
.tile-menu-list :deep(button:hover) { background: var(--hover-wash); box-shadow: none; }
.tile-menu-list :deep(button.danger-ink) { color: var(--danger-ink); }
.tile-menu-list :deep(button:disabled) { opacity: .5; }
@media (pointer: coarse) {
  summary { width: 44px; height: 44px; }
  .tile-menu-list { top: 48px; }
  .tile-menu-list :deep(button) { min-height: 44px; }
}
</style>
