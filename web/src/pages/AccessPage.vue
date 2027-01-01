<script setup>
// AccessPage — 「接入」的第一页：启动器地址，以及启动器给了一串代码时去哪里填。
// 联盟绑定和服务器接入各有自己的页面，在这一页上方的子标签里。
import { useI18n } from 'vue-i18n'
import LauncherCard from '../components/LauncherCard.vue'

defineProps({ oidcEnabled: { type: Boolean, default: false } })
const { t } = useI18n()
</script>

<template>
  <LauncherCard />
  <section v-if="oidcEnabled" class="card">
    <h2>{{ t('access.deviceTitle') }}</h2>
    <p class="muted">{{ t('access.deviceBody') }}</p>
    <!-- 整页跳转：设备页是启动器授权流的独立页面，不带后台导航 -->
    <a class="go" href="/device">{{ t('access.deviceGo') }}</a>
  </section>
  <section class="card">
    <h2>{{ t('access.stuckTitle') }}</h2>
    <p class="muted">{{ t('access.stuckBody') }}</p>
    <a class="go" href="/help">{{ t('access.stuckGo') }}</a>
  </section>
</template>

<style scoped>
.card h2 { margin: 0 0 8px; font-size: var(--fs-l); }
.card p { margin: 0 0 12px; }
.go { font-weight: 600; }
</style>
