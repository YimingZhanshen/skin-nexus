<script setup>
// RoomNav.vue — 我的后台的标题导航。八间屋子都摆在页面标题的位置，当前这间就是标题。
//
// 这个组件在后台各页之间不卸载：短线是同一根元素滑过去，标签一项也不重排。尺寸约束
// 写在 style.css 的 .rooms 注释里，改样式前先看那四条。
import { computed, inject, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { badgeText, roomOf } from '../../roomNav.js'
import { viewURLs } from '../../routes.js'

const props = defineProps({
  view: { type: String, required: true },
  extPath: { type: String, default: '' },
  rooms: { type: Array, default: () => [] },
})
const emit = defineEmits(['open-ext'])

const { t, locale } = useI18n()
const goto = inject('gotoView', null)
const strip = ref(null)
const ink = ref({ x: 0, w: 0 })
const live = ref(false) // 第一次定位不滑，否则刷新页面时短线会从最左边飞过来

const activeId = computed(() => roomOf(props.view, props.extPath))
const current = computed(() => props.rooms.find((r) => r.id === activeId.value) || null)
const label = (r) => r.label || t(r.labelKey)
const href = (r) => r.path || viewURLs[r.tabs[0].id]

// 地址是真的，中键和 Ctrl 点击照常开新标签；只有普通左键走站内切换。
function plain(e) {
  return e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey
}
function enter(e, r) {
  if (!plain(e)) return
  e.preventDefault()
  if (r.path) emit('open-ext', r.path)
  else if (activeId.value !== r.id || props.view !== r.tabs[0].id) goto(r.tabs[0].id)
}
function enterTab(e, tab) {
  if (!plain(e)) return
  e.preventDefault()
  goto(tab.id)
}

function place() {
  const box = strip.value
  const on = box && box.querySelector('[aria-current]')
  if (!on) { ink.value = { x: 0, w: 0 }; return }
  ink.value = { x: on.offsetLeft, w: on.offsetWidth }
  // 标签放不下时把当前项带进视野；只动这一条的横向滚动，不动整页。
  const pad = 16
  if (on.offsetLeft < box.scrollLeft) box.scrollLeft = on.offsetLeft - pad
  else if (on.offsetLeft + on.offsetWidth > box.scrollLeft + box.clientWidth) {
    box.scrollLeft = on.offsetLeft + on.offsetWidth - box.clientWidth + pad
  }
}
let ro = null
onMounted(() => {
  place()
  ro = new ResizeObserver(place)
  ro.observe(strip.value)
  requestAnimationFrame(() => { live.value = true })
})
onBeforeUnmount(() => { if (ro) ro.disconnect() })
watch([activeId, () => props.rooms.length, locale], () => nextTick(place))
</script>

<template>
  <h1 v-if="current" class="sr-only">{{ label(current) }}</h1>
  <nav ref="strip" class="rooms" :aria-label="t('nav.rooms')">
    <a v-for="r in rooms" :key="r.id" class="room-tab" :class="{ active: r.id === activeId, sep: r.sep }"
       :href="href(r)" :aria-current="r.id === activeId ? 'page' : undefined" @click="enter($event, r)">
      {{ label(r) }}<span v-if="r.badge" class="nav-badge"><span aria-hidden="true">{{ badgeText(r.badge) }}</span><span class="sr-only">{{ t('nav.unread', { n: r.badge }) }}</span></span>
    </a>
    <i class="rooms-ink" :class="{ live }" :style="{ width: ink.w + 'px', transform: `translateX(${ink.x}px)` }" aria-hidden="true"></i>
  </nav>
  <nav v-if="current && current.tabs.length > 1" class="tabs subrooms" :aria-label="label(current)">
    <a v-for="tab in current.tabs" :key="tab.id" class="tab" :class="{ active: tab.id === view }"
       :href="viewURLs[tab.id]" :aria-current="tab.id === view ? 'page' : undefined" @click="enterTab($event, tab)">{{ t(tab.labelKey) }}</a>
  </nav>
</template>
