<script setup>
// DashboardPage — 更衣间，登录后的第一页。左边是角色现在的样子，右边是衣柜，点一件
// 就穿上；换装的先后、回滚和撤回都在 useWardrobe 里，这里只管画。
//
// 右边的格子是服务端缩略图，整页只有左边一个 WebGL 画布。
import { computed, inject, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import MarkdownIt from 'markdown-it'
import DOMPurify from 'dompurify'
import { api } from '../api.js'
import { guard401 } from '../session.js'
import { formatBytes } from '../format.js'
import { recallRole, rememberRole, useWardrobe, wornTid } from '../composables/useWardrobe.js'
import EmptyState from '../components/EmptyState.vue'
import LauncherCard from '../components/LauncherCard.vue'
import Pager from '../components/Pager.vue'
import SkinPreview from '../components/SkinPreview.vue'
import SkyScene from '../components/SkyScene.vue'
import PluginSlot from '../components/plugin/PluginSlot.vue'

const { t } = useI18n()
const props = defineProps({ readMe: { type: Function, required: true } })
const goto = inject('gotoView', null)

const {
  players, ready, player, playerId, saving, failure, undo, loadError,
  load: loadRoles, choose, wear, takeBack, dismiss,
} = useWardrobe({ api, onSessionLoss: guard401, remember: rememberRole, recall: recallRole })

// ---- 衣柜 ----
const kind = ref('skin')
const q = ref('')
const page = ref(1)
const rows = ref([])
const total = ref(0)
const loading = ref(false)
const wardErr = ref('')
// 加上最前面的「上传」正好一打：四列三行，窄屏三列四行
const PAGE_SIZE = 11
const pages = computed(() => Math.max(1, Math.ceil(total.value / PAGE_SIZE)))
let seq = 0
let timer = 0

async function loadWard() {
  const mine = ++seq
  loading.value = true
  wardErr.value = ''
  try {
    const d = await api.wearable(kind.value, q.value.trim(), page.value, PAGE_SIZE)
    if (mine !== seq) return
    rows.value = d.textures || []
    total.value = d.total || 0
  } catch (e) {
    if (mine === seq && !guard401(e)) wardErr.value = e.message
  } finally {
    if (mine === seq) loading.value = false
  }
}
function setKind(v) {
  if (kind.value === v) return
  kind.value = v
  failure.value = null
  page.value = 1
  rows.value = []
  loadWard()
}
watch(q, () => {
  clearTimeout(timer)
  timer = setTimeout(() => { page.value = 1; loadWard() }, 300)
})
function goPage(p) {
  if (p < 1 || p > pages.value) return
  page.value = p
  loadWard()
}
const worn = (r) => !!player.value && wornTid(player.value, kind.value) === Number(r.id)
const nameOf = (r) => (r.named ? r.label : t(kind.value === 'cape' ? 'picker.unnamedCape' : 'picker.unnamedSkin'))
const wearing = computed(() => wornTid(player.value, kind.value) > 0)

// ---- 结果提示：成功给「换回来」，失败说原因 ----
const noteText = computed(() => {
  if (saving.value) return ''
  if (failure.value) return t('room.wearFailed', { reason: failure.value.reason })
  const u = undo.value
  if (!u) return ''
  const role = u.before.Name
  if (u.label) return t('room.wore', { name: u.label, role })
  return t(u.kind === 'cape' ? 'room.capeOff' : 'room.skinOff', { role })
})

// ---- 账号：用量与待办 ----
const me = ref(null)
const pageErr = ref('')
const usage = computed(() => (me.value
  ? t('dashboard.usageLine', { n: me.value.playerCount ?? 0, limit: me.value.playerLimit ?? '—', storage: formatBytes(me.value.storageBytes ?? 0) })
  : ''))
const todos = computed(() => {
  const u = me.value
  if (!u) return []
  const list = []
  if (ready.value && !players.value.length) list.push({ key: 'role', text: t('room.todoRole'), go: 'players' })
  if (u.email && u.emailVerified === false) list.push({ key: 'mail', text: t('room.todoMail'), go: 'profile' })
  if (u.totp_enabled === false) list.push({ key: 'totp', text: t('room.todoTotp'), go: 'profile' })
  const n = Number(u.unreadNotifications || 0)
  if (n) list.push({ key: 'inbox', text: t('room.todoInbox', { n }), go: 'notifications' })
  return list
})
async function loadMe() {
  // readMe 返回 null 表示有更新的一次读取接手了，保留上一次的数据，不清空
  try {
    const u = await props.readMe()
    if (u) me.value = u
  } catch (e) { pageErr.value = e.message }
}

// ---- 公告：客户端这一层消毒 ----
// markdown-it 渲染原始 Markdown（linkify 让中文里的裸网址成为链接；html:false），再过
// DOMPurify。服务端另有一层 bluemonday，两层都要跑。
const announcement = ref('')
const md = new MarkdownIt({ html: false, linkify: true, typographer: false })
const announcementHtml = computed(() => (announcement.value ? DOMPurify.sanitize(md.render(announcement.value)) : ''))
async function loadAnnouncement() {
  try {
    const d = await fetch('/api/v1/announcement').then((r) => r.json())
    announcement.value = d.announcement || ''
  } catch { announcement.value = '' }
}

onMounted(() => {
  loadRoles()
  loadWard()
  loadMe()
  loadAnnouncement()
})
onBeforeUnmount(() => { clearTimeout(timer); seq++ })
</script>

<template>
  <div class="error" role="alert" v-if="pageErr || loadError">{{ pageErr || loadError }}</div>
  <div class="room">
    <section class="stage" :aria-label="t('room.stage')">
      <SkyScene />
      <SkinPreview v-if="player && player.SkinURL" class="stage-view" fluid pose="idle" :zoom="0.78" :url="player.SkinURL" :cape-url="player.CapeURL"
                   :poster="player.SkinPreviewURL" :model-type="player.SkinModel" :label="t('room.stageLabel', { role: player.Name })" />
      <p v-else-if="ready" class="stage-empty">{{ player ? t('room.noSkin') : t('room.noRole') }}
        <button v-if="!player" @click="goto('players')">{{ t('room.makeRole') }}</button>
      </p>
      <span v-if="player" class="nameplate stage-name">{{ player.Name }}</span>
      <div v-if="players.length > 1" class="stage-roles" role="group" :aria-label="t('room.roles')">
        <button v-for="p in players" :key="p.ID" class="role-chip" :aria-pressed="p.ID === playerId ? 'true' : 'false'" @click="choose(p.ID)">{{ p.Name }}</button>
      </div>
    </section>

    <section class="ward" :aria-label="t('room.ward')">
      <div class="ward-bar">
        <div class="seg" role="group" :aria-label="t('dashboard.colType')">
          <button :aria-pressed="kind === 'skin' ? 'true' : 'false'" @click="setKind('skin')">{{ t('dashboard.typeSkin') }}</button>
          <button :aria-pressed="kind === 'cape' ? 'true' : 'false'" @click="setKind('cape')">{{ t('dashboard.typeCape') }}</button>
        </div>
        <input v-model="q" class="ward-search" type="search" :placeholder="t('picker.search')" :aria-label="t('picker.search')" />
        <button class="secondary" :disabled="!wearing || !!saving" @click="wear(kind, null)">{{ t(kind === 'cape' ? 'room.takeOffCape' : 'room.takeOffSkin') }}</button>
      </div>
      <!-- 提示行的高度一直留着：出现和消失都不推动下面的格子 -->
      <div class="ward-note" :class="{ bad: failure }" role="status">
        <span v-if="noteText" class="note-text">{{ noteText }}</span>
        <button v-if="noteText && undo && !failure" class="ghost" @click="takeBack">{{ t('room.undo') }}</button>
        <button v-if="noteText" class="ghost" :aria-label="t('common.close')" @click="dismiss">×</button>
        <span v-if="!noteText" class="muted">{{ saving ? t('room.saving') : t('room.hint') }}</span>
      </div>
      <div class="error" role="alert" v-if="wardErr">{{ wardErr }}</div>
      <div class="ward-grid" :aria-busy="loading ? 'true' : 'false'">
        <a class="cloth add" href="/user/upload" @click.exact.prevent="goto('upload')">
          <span class="cloth-pic plus" aria-hidden="true">+</span><span class="cloth-name">{{ t('nav.upload') }}</span>
        </a>
        <button v-for="r in rows" :key="r.id" class="cloth" :class="{ on: worn(r) }" :disabled="!player || !!saving"
                :aria-pressed="worn(r) ? 'true' : 'false'" :title="nameOf(r)" @click="wear(kind, r)">
          <span class="cloth-pic">
            <span class="fig" :class="{ flat: kind === 'cape' || !r.previewURL }"><img :src="r.previewURL || r.url" alt="" loading="lazy" decoding="async" /></span>
          </span>
          <span class="cloth-name">{{ nameOf(r) }}</span>
          <span v-if="worn(r)" class="cloth-on">{{ t('room.on') }}</span>
        </button>
        <template v-if="loading && !rows.length"><span v-for="n in 7" :key="'s' + n" class="cloth skeleton" aria-hidden="true"></span></template>
      </div>
      <EmptyState v-if="!loading && !rows.length && !wardErr" :text="q ? t('picker.emptyFiltered') : t('picker.empty')" :hint="t('room.emptyHint')">
        <button class="secondary" @click="goto('skinlib')">{{ t('closet.goSkinlib') }}</button>
      </EmptyState>
      <div class="ward-foot">
        <button class="ghost" @click="goto('closet')">{{ t('room.tidy') }}</button>
        <Pager :page="page" :pages="pages" :total="total" align="end" @update:page="goPage" />
      </div>
    </section>
  </div>

  <div class="under">
    <LauncherCard />
    <section class="card">
      <h2>{{ t('room.todoTitle') }}</h2>
      <ul v-if="todos.length" class="todos">
        <li v-for="x in todos" :key="x.key"><button class="todo" @click="goto(x.go)"><span>{{ x.text }}</span><span aria-hidden="true">›</span></button></li>
      </ul>
      <p v-else-if="me" class="muted">{{ t('room.todoNone') }}</p>
      <h3>{{ t('dashboard.usageTitle') }}</h3>
      <p class="usage">{{ usage }}</p>
    </section>
  </div>
  <section class="card" v-if="announcement">
    <h2>{{ t('dashboard.announcement') }}</h2>
    <div class="md md-wide" v-html="announcementHtml"></div>
  </section>
  <PluginSlot slot="dashboard.cards" />
</template>

<style scoped>
.room { display: grid; grid-template-columns: minmax(0, 5fr) minmax(0, 7fr); gap: 16px; margin-bottom: 16px; }
.stage {
  position: relative; min-height: 560px; overflow: hidden; border-radius: var(--r-l); corner-shape: squircle;
  background: var(--panel); box-shadow: var(--shadow);
}
.stage-view { z-index: 1; }
/* 名牌贴着舞台上沿，角色头顶就在它下面 */
.stage-name { position: absolute; z-index: 2; top: 20px; left: 50%; max-width: calc(100% - 32px); transform: translateX(-50%); }
.stage-empty {
  position: absolute; z-index: 1; left: 24px; right: 24px; top: 50%; margin: 0; padding: 16px; transform: translateY(-50%);
  display: grid; justify-items: center; gap: 12px; text-align: center; border-radius: var(--r-m); background: var(--glass-solid);
}
.stage-roles {
  position: absolute; z-index: 2; left: 16px; right: 16px; bottom: 16px; display: flex; gap: 4px; justify-content: safe center;
  overflow-x: auto; scrollbar-width: none;
}
.role-chip {
  flex: none; min-height: 36px; max-width: 160px; padding: 0 16px; border-radius: var(--r-s); background: var(--glass-solid); color: var(--moon);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap; box-shadow: inset 0 0 0 1px var(--rim);
}
.role-chip:hover { background: var(--panel); box-shadow: inset 0 0 0 1px var(--line-strong); }
.role-chip[aria-pressed="true"] { background-color: var(--cinnabar); background-image: var(--btn-sheen); color: var(--on-cinnabar); }

.ward { min-width: 0; display: flex; flex-direction: column; padding: 16px; border-radius: var(--r-l); corner-shape: squircle; background: var(--panel); border: 1px solid var(--line); box-shadow: var(--shadow); }
.ward-bar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
.ward-search { flex: 1 1 160px; min-width: 0; min-height: 40px; }
.ward-note { display: flex; align-items: center; gap: 4px; min-height: 48px; font-size: var(--fs-s); }
.ward-note .note-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; font-weight: 600; }
.ward-note.bad .note-text { color: var(--danger-ink); }
.ward-note .ghost { flex: none; color: var(--jade); font-weight: 600; }
.ward-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 8px; }
.cloth {
  position: relative; display: flex; flex-direction: column; min-width: 0; min-height: 144px; padding: 8px; border: 0; border-radius: var(--r-m);
  background: var(--hover-wash); color: var(--moon); font-size: var(--fs-s); font-weight: 600; text-align: center; text-decoration: none;
}
.cloth:hover { background: var(--accent-wash); color: var(--moon); box-shadow: none; text-decoration: none; }
.cloth:disabled { opacity: 1; cursor: default; }
.cloth.on { background: radial-gradient(70% 60% at 50% 40%, var(--spot), transparent), var(--accent-wash); box-shadow: inset 0 0 0 2px var(--jade); }
.cloth-pic { flex: 1; display: grid; place-items: center; min-height: 104px; }
.cloth-pic .fig { --fh: 104px; }
.cloth-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; line-height: 24px; }
.cloth-on { position: absolute; left: 8px; top: 8px; padding: 0 8px; border-radius: 8px; background: var(--cinnabar); color: var(--on-cinnabar); font-size: var(--fs-xs); line-height: 20px; }
.plus { font-size: 48px; font-weight: 400; color: var(--jade); }
.ward-foot { display: flex; align-items: center; justify-content: space-between; gap: 8px; margin-top: auto; padding-top: 12px; }
.ward-foot .ghost { padding-left: 0; color: var(--jade); font-weight: 600; }
.ward-foot :deep(.pager) { margin: 0; }

.under { display: grid; grid-template-columns: minmax(0, 7fr) minmax(0, 5fr); gap: 16px; }
.under h2 { margin: 0 0 8px; font-size: var(--fs-l); }
.under h3 { margin: 16px 0 4px; font-size: var(--fs-s); font-weight: 600; color: var(--muted); }
.usage { margin: 0; }
.todos { list-style: none; margin: 0; padding: 0; display: grid; gap: 4px; }
.todo {
  width: 100%; display: flex; justify-content: space-between; gap: 12px; padding: 8px 12px; background: var(--hover-wash); color: var(--moon); text-align: left;
}
.todo:hover { background: var(--accent-wash); color: var(--moon); box-shadow: none; }

/* 公告排版：链接、引用线、标题节奏。内容里的 emoji 是公告作者写的，不剥离。 */
.md { margin-top: 8px; line-height: 1.75; font-size: var(--fs-m); }
/* 主题包把 .md 段落限在 34em；公告卡要用满卡片宽度 */
.md.md.md-wide :deep(p), .md.md.md-wide :deep(li) { max-width: none; }
.md :deep(h1) { font-size: var(--fs-xl); margin: 4px 0 8px; }
.md :deep(h2) { font-size: var(--fs-l); margin: 24px 0 8px; }
.md :deep(h3) { font-size: var(--fs-m); margin: 16px 0 4px; }
.md :deep(p) { margin: 8px 0; }
.md :deep(ul), .md :deep(ol) { margin: 8px 0; padding-left: 24px; }
.md :deep(li) { margin: 4px 0; }
.md :deep(a) { color: var(--jade); text-decoration: underline; text-underline-offset: 3px; }
.md :deep(code) { background: var(--hover-wash); padding: 2px 4px; border-radius: 4px; font-size: var(--fs-s); }
.md :deep(img) { max-width: 100%; border-radius: var(--r-m); }
.md :deep(blockquote) { margin: 8px 0; padding: 4px 16px; border-left: 3px solid var(--gold); color: var(--muted); }
.md :deep(hr) { border: none; border-top: 1px solid var(--border); margin: 16px 0; }
.md :deep(table) { border-collapse: collapse; font-size: var(--fs-s); margin: 8px 0; }
.md :deep(th), .md :deep(td) { border: 1px solid var(--border); padding: 8px; }

@media (max-width: 1023px) {
  .room, .under { grid-template-columns: minmax(0, 1fr); }
  .stage { min-height: 400px; }
}
@media (max-width: 760px) {
  .stage { min-height: 0; height: 320px; }
  .stage .stage-view { top: 28px; } /* 舞台矮，人往下让开头顶的名牌 */
  .stage-name { top: 12px; }
  .ward { padding: 12px; }
  .ward-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .cloth { min-height: 128px; }
  .cloth-pic { min-height: 88px; }
  .cloth-pic .fig { --fh: 88px; }
}
</style>
