<script setup>
// TopBar.vue — 品牌、我的后台、皮肤库、帮助，右侧是语言和账号。
//
// 落地页和详情页的顶栏由 Go 模板出（server/cmd/skin-nexus/shell.go），两边共用
// shell.css，顺序和尺寸一致：从那边点「我的后台」进来，标签待在原来的位置。
// 「我的后台」对谁都在第一位；没登录时点它先登录，登录完直接进更衣间。
import { computed, inject, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { setLocale } from '../../i18n.js'
import { badgeText, roomOf } from '../../roomNav.js'
import PluginSlot from '../plugin/PluginSlot.vue'

const props = defineProps({
  view: { type: String, required: true },
  menuOpen: { type: Boolean, default: false },
  siteName: { type: String, default: '' },
  brandSvg: { type: String, default: '' },
  brandLogo: { type: String, default: '' }, // 启用中的主题包自带的标志
  photo: { type: Boolean, default: false }, // 站点开了场景合影
})
const emit = defineEmits(['toggle-menu', 'logout', 'mine'])

const { t, locale } = useI18n()
const user = inject('sessionUser', null)
const goto = inject('gotoView', null)
const inRoom = computed(() => !!(user && user.value) && !!roomOf(props.view, 'x'))
// 进了后台，「消息」那一项自己带角标，这里不再重复。
const unread = computed(() => (user && user.value && !inRoom.value ? Number(user.value.unreadNotifications || 0) : 0))

function go(e, act) {
  if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
  e.preventDefault()
  act()
}
function onLocaleChange(e) {
  setLocale(e.target.value)
}

// 记下载入失败的地址，只对它退回 N 牌
const badLogo = ref('')

const bar = ref(null)
let unbend = null
onMounted(() => { if (window.__skinSky) unbend = window.__skinSky.bend(bar.value, 20, 14, 16) })
onBeforeUnmount(() => { if (unbend) unbend() })
</script>

<template>
  <header class="topbar">
    <div ref="bar" class="topbar-inner">
      <a class="brand" href="/" :title="siteName">
        <span v-if="brandLogo && brandLogo !== badLogo" class="brand-n"><img :src="brandLogo" :alt="siteName" width="32" height="32" @error="badLogo = brandLogo" /></span>
        <span v-else class="brand-n" v-html="brandSvg"></span>
        <span class="brand-name">{{ siteName }}</span>
      </a>
      <nav class="topnav" :aria-label="t('nav.menu')">
        <a href="/user/dashboard" :aria-current="inRoom ? 'page' : undefined" @click="go($event, () => emit('mine'))">
          {{ t('nav.mine') }}<span v-if="unread" class="unread-badge"><span aria-hidden="true">{{ badgeText(unread) }}</span><span class="sr-only">{{ t('nav.unread', { n: unread }) }}</span></span>
        </a>
        <a href="/skinlib" :aria-current="view === 'skinlib' ? 'page' : undefined" @click="go($event, () => goto('skinlib'))">{{ t('nav.skinlib') }}</a>
        <a v-if="photo" class="opt" href="/photo" :aria-current="view === 'photo' ? 'page' : undefined" @click="go($event, () => goto('photo'))">{{ t('nav.photo') }}</a>
        <a class="opt" href="/help" :aria-current="view === 'help' ? 'page' : undefined" @click="go($event, () => goto('help'))">{{ t('nav.help') }}</a>
      </nav>
      <div class="topbar-right" :class="{ open: menuOpen }">
        <a v-if="photo" class="topbar-act drawer-only" href="/photo" @click="go($event, () => goto('photo'))">{{ t('nav.photo') }}</a>
        <a class="topbar-act drawer-only" href="/help" @click="go($event, () => goto('help'))">{{ t('nav.help') }}</a>
        <select :value="locale" class="locale-sel" :aria-label="t('common.language')" @change="onLocaleChange">
          <option value="zh-CN">{{ t('common.langZh') }}</option>
          <option value="en">English</option>
        </select>
        <template v-if="user">
          <span class="who" :title="user.nickname"><span>{{ user.nickname }}</span></span>
          <button class="secondary" @click="emit('logout')">{{ t('common.logout') }}</button>
        </template>
        <template v-else>
          <button class="secondary" @click="goto('login')">{{ t('common.login') }}</button>
          <button @click="goto('register')">{{ t('common.register') }}</button>
        </template>
        <PluginSlot slot="app.topbar.after" />
      </div>
      <button class="secondary nav-toggle" :aria-expanded="menuOpen ? 'true' : 'false'"
              :aria-label="menuOpen ? t('common.close') : t('nav.menu')" @click="emit('toggle-menu')">
        <svg v-if="!menuOpen" class="nav-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor"
             stroke-width="1.7" stroke-linecap="round" aria-hidden="true"><path d="M4 6h16M4 12h16M4 18h16" /></svg>
        <svg v-else class="nav-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor"
             stroke-width="1.7" stroke-linecap="round" aria-hidden="true"><path d="M5 5l14 14M19 5L5 19" /></svg>
      </button>
    </div>
  </header>
</template>
