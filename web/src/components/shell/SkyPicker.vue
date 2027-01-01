<script setup>
// SkyPicker.vue — 选天色。状态归 sky-boot.js（首帧就要用，等不到 Vue 挂载），这里只
// 显示和转发。站点装了主题包时 sky 是锁住的，整组不渲染。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()
const SKIES = ['auto', 'day', 'dusk', 'rain', 'night']
const sky = window.__skinSky
const shown = !!sky && !sky.locked
const choice = ref(shown ? sky.choice() : 'auto')
const sync = () => { choice.value = sky.choice() }
onMounted(() => { if (shown) window.addEventListener('skin:sky', sync) })
onBeforeUnmount(() => window.removeEventListener('skin:sky', sync))
</script>

<template>
  <div v-if="shown" class="skies" role="group" :aria-label="t('sky.label')">
    <button v-for="s in SKIES" :key="s" type="button" :aria-pressed="choice === s ? 'true' : 'false'" @click="sky.set(s)">{{ t('sky.' + s) }}</button>
  </div>
</template>
