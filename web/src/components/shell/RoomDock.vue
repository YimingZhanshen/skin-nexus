<script setup>
// RoomDock.vue — 手机底栏，桌面不显示（样式在 style.css 的 .dock）。屋子和高亮规则都来自
// roomNav.js，和标题导航是同一份；切换时五格宽度固定、角标不占位，一像素也不动。
import { computed, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import { badgeText, dockRooms, plainClick, roomHref, roomOf } from '../../roomNav.js'

const props = defineProps({
  view: { type: String, required: true },
  extPath: { type: String, default: '' },
  rooms: { type: Array, default: () => [] },
})
const { t } = useI18n()
const goto = inject('gotoView', null)
const items = computed(() => dockRooms(props.rooms))
const activeId = computed(() => roomOf(props.view, props.extPath))

function enter(e, r) {
  if (!plainClick(e)) return
  e.preventDefault()
  if (props.view !== r.tabs[0].id) goto(r.tabs[0].id)
}
</script>

<template>
  <nav class="dock" :aria-label="t('nav.dock')">
    <a v-for="r in items" :key="r.id" class="dock-item" :class="{ mid: r.id === 'upload' }"
       :href="roomHref(r)" :aria-current="r.id === activeId ? 'page' : undefined" @click="enter($event, r)">
      <span class="dock-label">{{ t(r.labelKey) }}<span v-if="r.badge" class="nav-badge"><span aria-hidden="true">{{ badgeText(r.badge) }}</span><span class="sr-only">{{ t('nav.unread', { n: r.badge }) }}</span></span></span>
    </a>
  </nav>
</template>
