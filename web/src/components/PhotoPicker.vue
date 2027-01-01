<script setup>
// PhotoPicker — 合影的选皮抽屉：桌面贴右边，手机从底部升起，照片一直看得见。
//
// 是原生 <dialog>：焦点进出、Esc、背后的页面不可点，都由浏览器负责。点一件马上生效，
// 抽屉不关，方便接着换；动作和朝向也在这里调。
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api.js'
import { guard401 } from '../session.js'
import { POSES, TURNS } from '../composables/useGroupPhoto.js'
import Pager from './Pager.vue'

const props = defineProps({
  open: { type: Boolean, default: false },
  who: { type: Object, default: null }, // 这个位置上现在是谁
  member: { type: Boolean, default: false },
})
const emit = defineEmits(['close', 'pick', 'change', 'remove', 'login'])
const { t } = useI18n()

const dlg = ref(null)
const tab = ref(props.member ? 'mine' : 'library')
const q = ref('')
const page = ref(1)
const pages = ref(1)
const roles = ref([])
const items = ref([])
const loading = ref(false)
const err = ref('')
let seq = 0
let timer = 0

const role = (p) => ({
  key: 'r' + p.ID, name: p.Name, skin: p.SkinURL, cape: p.CapeURL || '', slim: p.SkinModel === 'slim', preview: p.SkinPreviewURL || '',
})
const mine = (r) => ({
  key: 't' + r.id, name: r.named ? r.label : t('picker.unnamedSkin'), skin: r.url, cape: '', slim: r.model === 'slim', preview: r.previewURL || '',
})
const shared = (r) => ({
  key: 't' + r.tid, name: r.name || t('picker.unnamedSkin'), skin: r.textureURL, cape: '', slim: r.model === 'slim', preview: r.previewURL || '',
})
const shownRoles = computed(() => {
  const k = q.value.trim().toLowerCase()
  return tab.value === 'mine' && page.value === 1 ? roles.value.filter((r) => r.name.toLowerCase().includes(k)) : []
})
const nothing = computed(() => !loading.value && !err.value && !items.value.length && !shownRoles.value.length)

async function load() {
  const my = ++seq
  loading.value = true
  err.value = ''
  try {
    if (tab.value === 'mine') {
      const [p, d] = await Promise.all([api.players(), api.wearable('skin', q.value.trim(), page.value, 12)])
      if (my !== seq) return
      roles.value = (p.players || []).filter((x) => x.SkinURL).map(role)
      items.value = (d.textures || []).map(mine)
      pages.value = Math.max(1, Math.ceil((d.total || 0) / 12))
    } else {
      const d = await api.skinlib({ filter: 'skin', sort: 'likes', keyword: q.value.trim(), page: page.value })
      if (my !== seq) return
      items.value = (d.items || []).map(shared)
      pages.value = Math.max(1, Math.ceil((d.total || 0) / (d.perPage || 20)))
    }
  } catch (e) {
    if (my !== seq) return
    items.value = []
    if (!guard401(e)) err.value = e.message
  } finally {
    if (my === seq) loading.value = false
  }
}
function turnTo(v) {
  if (tab.value === v) return
  tab.value = v
  q.value = ''
  page.value = 1
  items.value = []
  load()
}
function goPage(p) { page.value = p; load() }
function onSearch() {
  clearTimeout(timer)
  timer = setTimeout(() => { page.value = 1; load() }, 300)
}

watch(() => props.open, async (on) => {
  if (!on) { if (dlg.value && dlg.value.open) dlg.value.close(); return }
  await nextTick()
  if (!dlg.value || dlg.value.open) return
  dlg.value.showModal()
  load()
})
onBeforeUnmount(() => { seq++; clearTimeout(timer) })
// 落在 dialog 自己身上的点击来自遮罩
function onClick(e) { if (e.target === dlg.value) emit('close') }
</script>

<template>
  <dialog ref="dlg" class="photo-drawer" :aria-label="who ? t('photo.changeWho', { name: who.name }) : t('photo.pickTitle')"
          @cancel.prevent="emit('close')" @click="onClick">
    <div class="pd-inner">
      <div class="pd-head">
        <h2>{{ who ? who.name : t('photo.pickTitle') }}</h2>
        <button v-if="who" type="button" class="danger-outline small" @click="emit('remove')">{{ t('photo.remove') }}</button>
        <button type="button" class="small" @click="emit('close')">{{ t('photo.done') }}</button>
      </div>
      <div class="pd-bar">
        <div v-if="member" class="seg" role="group" :aria-label="t('photo.from')">
          <button type="button" :aria-pressed="tab === 'mine' ? 'true' : 'false'" @click="turnTo('mine')">{{ t('photo.mine') }}</button>
          <button type="button" :aria-pressed="tab === 'library' ? 'true' : 'false'" @click="turnTo('library')">{{ t('nav.skinlib') }}</button>
        </div>
        <input v-model="q" type="search" :placeholder="t('photo.search')" :aria-label="t('photo.search')" @input="onSearch" />
      </div>
      <p v-if="err" class="error" role="alert">{{ err }}</p>
      <div class="pd-list" :aria-busy="loading ? 'true' : 'false'">
        <template v-if="shownRoles.length">
          <h3>{{ t('nav.players') }}</h3>
          <div class="pd-grid">
            <button v-for="r in shownRoles" :key="r.key" type="button" class="pd-item" :aria-pressed="who && who.key === r.key ? 'true' : 'false'" @click="emit('pick', r)">
              <span class="fig" :class="{ flat: !r.preview }"><img :src="r.preview || r.skin" alt="" loading="lazy" decoding="async" /></span><span class="pd-name">{{ r.name }}</span>
            </button>
          </div>
          <h3 v-if="items.length">{{ t('nav.closet') }}</h3>
        </template>
        <div class="pd-grid">
          <button v-for="r in items" :key="r.key" type="button" class="pd-item" :aria-pressed="who && who.key === r.key ? 'true' : 'false'" @click="emit('pick', r)">
            <span class="fig"><img :src="r.preview" alt="" loading="lazy" decoding="async" /></span><span class="pd-name" :title="r.name">{{ r.name }}</span>
          </button>
        </div>
        <p v-if="nothing" class="muted">{{ q ? t('photo.noMatch') : t(tab === 'mine' ? 'photo.emptyMine' : 'photo.emptyLibrary') }}</p>
        <Pager :page="page" :pages="pages" @update:page="goPage" />
        <p v-if="!member" class="muted">{{ t('photo.guestHint') }} <button type="button" class="ghost" @click="emit('login')">{{ t('common.login') }}</button></p>
      </div>
      <div v-if="who" class="pd-act">
        <div class="seg" role="group" :aria-label="t('photo.pose')">
          <button v-for="p in POSES" :key="p" type="button" :aria-pressed="who.pose === p ? 'true' : 'false'" @click="emit('change', { pose: p })">{{ t('photo.poses.' + p) }}</button>
        </div>
        <div class="seg" role="group" :aria-label="t('photo.turn')">
          <button v-for="(v, k) in TURNS" :key="k" type="button" :aria-pressed="who.turn === k ? 'true' : 'false'" @click="emit('change', { turn: k })">{{ t('photo.turns.' + k) }}</button>
        </div>
      </div>
    </div>
  </dialog>
</template>

<style scoped>
.photo-drawer {
  width: 400px; max-width: 100%; height: 100dvh; max-height: none; margin: 0 0 0 auto; padding: 0;
  border: 0; border-left: 1px solid var(--line-strong); background: var(--panel); color: var(--text); box-shadow: var(--shadow-lift);
}
.photo-drawer::backdrop { background: rgba(0, 0, 0, .12); }
.pd-inner { display: flex; flex-direction: column; gap: 12px; height: 100%; padding: 16px; box-sizing: border-box; }
.pd-head { display: flex; align-items: center; gap: 8px; }
.pd-head h2 { flex: 1; min-width: 0; margin: 0; font-size: var(--fs-l); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pd-bar { display: flex; flex-wrap: wrap; gap: 8px; }
.pd-bar .seg { flex: 1 0 100%; }
.seg button { flex: 1; white-space: nowrap; }
.pd-bar input { flex: 1; min-width: 0; }
.pd-list { flex: 1; min-height: 0; overflow-y: auto; overscroll-behavior: contain; }
.pd-list h3 { margin: 8px 0 4px; font-size: var(--fs-s); color: var(--muted); }
.pd-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 4px; }
.pd-item {
  --fh: 112px; display: flex; flex-direction: column; align-items: center; gap: 4px; min-width: 0; padding: 8px 4px;
  border: 2px solid transparent; border-radius: var(--r-m); background: none; box-shadow: none; color: var(--text);
}
.pd-item:hover { background: var(--hover-wash); box-shadow: none; }
.pd-item[aria-pressed="true"] { border-color: var(--jade); background: var(--accent-wash); }
.pd-name { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--fs-xs); font-weight: 600; }
.pd-act { display: flex; flex-direction: column; gap: 8px; padding-top: 12px; border-top: 1px solid var(--line); }
@media (max-width: 760px) {
  .photo-drawer { width: 100%; height: 52dvh; margin: auto 0 0; border-left: 0; border-top: 1px solid var(--line-strong); border-radius: var(--r-l) var(--r-l) 0 0; }
  .pd-inner { gap: 8px; padding: 12px 16px calc(12px + env(safe-area-inset-bottom, 0px)); }
  .pd-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); }
  .pd-item { --fh: 88px; }
}
</style>
