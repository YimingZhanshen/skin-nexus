<script setup>
// LauncherCard.vue — 把站点接到启动器：地址、复制、拖拽。更衣间和「接入」各放一张。
import { onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()
const aliUrl = `${location.origin}/api/yggdrasil`
const copyState = ref('') // '' | 'ok' | 'fail'
let timer = 0

async function copyAli() {
  try {
    await navigator.clipboard.writeText(aliUrl)
    copyState.value = 'ok'
  } catch { copyState.value = 'fail' }
  clearTimeout(timer)
  timer = setTimeout(() => { copyState.value = '' }, 2000)
}

// 拖拽快速配置：authlib-injector《启动器技术规范》「通过拖拽设置」规定
// text/plain 载荷 = authlib-injector:yggdrasil-server:{encodeURIComponent(API根)}、效果 copy；
// PCL2 FormMain_Drop 取 DataFormats.Text、前缀匹配后 WebUtility.UrlDecode（FormMain.xaml.cs:934）。
// 注意：裸 <a href> 拖出去的是 text/uri-list 裸 URL，启动器不认——必须走本 handler。
function onDragLauncher(e) {
  e.dataTransfer.setData('text/plain', 'authlib-injector:yggdrasil-server:' + encodeURIComponent(aliUrl))
  e.dataTransfer.dropEffect = 'copy'
}
onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <section class="card launcher">
    <h2>{{ t('dashboard.launcherTitle') }}</h2>
    <p class="muted">{{ t('dashboard.launcherHint') }}</p>
    <code class="ali">{{ aliUrl }}</code>
    <div class="row">
      <button @click="copyAli">{{ copyState === 'ok' ? t('dashboard.copied') : copyState === 'fail' ? t('dashboard.copyFail') : t('dashboard.copy') }}</button>
      <!-- draggable label: payload authlib-injector:yggdrasil-server:{url} (launcher spec DnD) -->
      <a class="drag-btn" :href="aliUrl" draggable="true" @dragstart="onDragLauncher" @click.prevent>{{ t('dashboard.dragBtn') }}</a>
    </div>
    <p class="muted tutor">{{ t('dashboard.launcherTutor') }}</p>
  </section>
</template>

<style scoped>
.launcher h2 { margin: 0 0 8px; font-size: var(--fs-l); }
.launcher p { margin: 0 0 12px; }
.launcher .tutor { margin: 12px 0 0; font-size: var(--fs-xs); }
.ali {
  display: block; margin: 0 0 12px; padding: 12px 16px; border-radius: var(--r-s);
  background: var(--hover-wash); font-size: var(--fs-s); overflow-wrap: anywhere; user-select: all;
}
.drag-btn {
  display: inline-block; padding: 8px 16px; border: 1px dashed var(--jade); border-radius: var(--r-s);
  color: var(--jade); font-size: var(--fs-s); font-weight: 600; text-decoration: none; cursor: grab;
}
.drag-btn:hover { background: var(--accent-wash); color: var(--jade); text-decoration: none; }
</style>
