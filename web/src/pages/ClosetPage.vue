<script setup>
// ClosetPage — 整理衣柜：陈列架。点一件就穿到选中的角色上，其余操作收在每格右上角。
//
// 只有一个角色的账号不用选人；有几个角色时，选谁和更衣间记的是同一个人。
// 格子只用服务端缩略图，不建 WebGL；指纹不单独占一列，只在一件衣服什么名字都没有时
// 顶替名字，否则几件无名的分不清。
import { computed, inject, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api.js'
import { guard401 } from '../session.js'
import { confirmDialog, promptDialog } from '../dialog.js'
import { recallRole, rememberRole, useWardrobe, wornTid } from '../composables/useWardrobe.js'
import EmptyState from '../components/EmptyState.vue'
import Pager from '../components/Pager.vue'
import TileMenu from '../components/TileMenu.vue'
import { shortHash } from '../textureLabel.js'

const { t } = useI18n()
const goto = inject('gotoView', null)
const {
  players, ready, player, playerId, saving, failure, undo, loadError,
  load: loadRoles, choose, wear, takeBack, dismiss,
} = useWardrobe({ api, onSessionLoss: guard401, remember: rememberRole, recall: recallRole })

const closet = ref([])
const tab = ref('all') // all | skin | cape
const query = ref('')
const err = ref('')
const ok = ref('')
const page = ref(1)
const total = ref(0)
const PAGE_SIZE = 48
let searchTimer = null
const loading = ref(false)
// 切标签、搜索、翻页都走同一次读取；没有序号的话，慢的旧响应会盖掉新列表。
let reqSeq = 0
const busyId = ref(0) // 同一时刻只改一条（头像 / 改名 / 移出）

const totalPages = computed(() => Math.max(1, Math.ceil(total.value / PAGE_SIZE)))
// 「搜不到」和「柜子是空的」是两件事，标题不同；出路一样，都是上传或收藏。
const searched = computed(() => !!query.value.trim())

async function load() {
  const seq = ++reqSeq
  err.value = ''
  loading.value = true
  try {
    const d = await api.closet(page.value, PAGE_SIZE, query.value.trim(), tab.value === 'all' ? '' : tab.value)
    if (seq !== reqSeq) return
    closet.value = d.closet || []
    total.value = d.total || 0
  } catch (e) {
    if (seq === reqSeq && !guard401(e)) err.value = e.message
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

// 筛选和分页归服务端：上传会自动入柜，柜子和材质列表一样长，在一页里过滤会漏。
function setTab(v) { tab.value = v; page.value = 1; load() }
function onQuery() {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => { page.value = 1; load() }, 300)
}
function goPage(p) {
  if (p < 1 || p > totalPages.value || p === page.value) return
  page.value = p
  load()
}

// 备注名是自己起的，材质名是大家共用的；都没有时才露指纹。
const caption = (c) => c.itemName || c.description || shortHash(c.hash)
const kindOf = (c) => (c.type === 'cape' ? 'cape' : 'skin')
const worn = (c) => !!c.textureId && !!player.value && wornTid(player.value, kindOf(c)) === Number(c.textureId)

function wearIt(c) {
  ok.value = ''
  return wear(kindOf(c), { id: c.textureId, url: c.url, hash: c.hash, previewURL: c.previewURL, model: c.model, label: caption(c) })
}

const noteText = computed(() => {
  if (failure.value) return t('room.wearFailed', { reason: failure.value.reason })
  const u = undo.value
  return u && !saving.value ? t('room.wore', { name: u.label, role: u.before.Name }) : ''
})

// 材质已经删掉的旧条目没法做头像，服务端也会拒绝。
async function setAsAvatar(c) {
  err.value = ''; ok.value = ''
  if (!c.textureId) { err.value = t('closet.orphanNoAvatar'); return }
  if (busyId.value) return
  busyId.value = c.id
  try {
    await api.setAvatar(c.textureId)
    ok.value = t('closet.avatarSet')
  } catch (e) { if (!guard401(e)) err.value = e.message } finally { busyId.value = 0 }
}

async function renameEntry(c) {
  if (busyId.value) return
  const next = await promptDialog(t('closet.renamePrompt'), c.itemName || '')
  if (next === null) return
  err.value = ''; ok.value = ''
  busyId.value = c.id
  try {
    await api.closetRename(c.id, next)
    await load()
  } catch (e) { if (!guard401(e)) err.value = e.message } finally { busyId.value = 0 }
}

async function removeEntry(c) {
  if (busyId.value) return
  if (!(await confirmDialog(t('closet.removeConfirm', { name: caption(c) })))) return
  err.value = ''; ok.value = ''
  busyId.value = c.id
  try {
    await api.closetRemove(c.id)
    // 移出这一页的最后一件时退回上一页，不留在空页上
    if (closet.value.length === 1 && page.value > 1) page.value -= 1
    await load()
  } catch (e) { if (!guard401(e)) err.value = e.message } finally { busyId.value = 0 }
}

onMounted(() => { load(); loadRoles() })
onBeforeUnmount(() => { clearTimeout(searchTimer); reqSeq++ })
</script>

<template>
  <section class="rack" :aria-label="t('closet.title', { count: total })">
    <div class="rack-head">
      <h2>{{ t('closet.title', { count: total }) }}</h2>
      <div class="seg" role="group" :aria-label="t('dashboard.colType')">
        <button :aria-pressed="tab === 'all' ? 'true' : 'false'" @click="setTab('all')">{{ t('closet.tabAll') }}</button>
        <button :aria-pressed="tab === 'skin' ? 'true' : 'false'" @click="setTab('skin')">{{ t('dashboard.typeSkin') }}</button>
        <button :aria-pressed="tab === 'cape' ? 'true' : 'false'" @click="setTab('cape')">{{ t('dashboard.typeCape') }}</button>
      </div>
      <input class="rack-search" type="search" :value="query" :placeholder="t('closet.searchPlaceholder')" :aria-label="t('closet.searchPlaceholder')"
             @input="query = $event.target.value; onQuery()" />
    </div>
    <div class="rack-who">
      <template v-if="players.length > 1">
        <span class="muted">{{ t('closet.wearTo') }}</span>
        <div class="seg roles" role="group" :aria-label="t('room.roles')">
          <button v-for="p in players" :key="p.ID" :aria-pressed="p.ID === playerId ? 'true' : 'false'" @click="choose(p.ID)">{{ p.Name }}</button>
        </div>
      </template>
      <span v-else-if="player" class="muted">{{ t('closet.wearOnly', { role: player.Name }) }}</span>
      <template v-else-if="ready">
        <span class="muted">{{ t('wear.noPlayers') }}</span>
        <button class="secondary" @click="goto('players')">{{ t('room.makeRole') }}</button>
      </template>
      <span class="rack-note" :class="{ bad: failure }" role="status">
        <template v-if="noteText">
          <span>{{ noteText }}</span>
          <button v-if="undo && !failure" class="ghost" @click="takeBack">{{ t('room.undo') }}</button>
          <button class="ghost" :aria-label="t('common.close')" @click="dismiss">×</button>
        </template>
        <span v-else-if="ok" class="good">{{ ok }}</span>
      </span>
    </div>
    <div class="error" role="alert" v-if="err || loadError">{{ err || loadError }}</div>
    <p class="muted" v-if="tab === 'cape'">{{ t('common.capeFlat') }}</p>

    <div class="closet-grid" v-if="loading && !closet.length" aria-hidden="true"><span v-for="n in 12" :key="n" class="hanger skeleton"></span></div>
    <ul class="closet-grid" v-else-if="closet.length" :aria-busy="loading ? 'true' : 'false'">
      <li v-for="c in closet" :key="c.id" class="hanger" :class="{ on: worn(c) }">
        <button class="hanger-wear" :disabled="!c.textureId || !player || !!saving" :aria-pressed="worn(c) ? 'true' : 'false'"
                :title="c.textureId ? caption(c) : t('closet.orphan')" @click="wearIt(c)">
          <span class="hanger-pic">
            <span v-if="c.previewURL || c.url" class="fig" :class="{ flat: !c.previewURL }"><img :src="c.previewURL || c.url" alt="" loading="lazy" decoding="async" /></span>
            <span v-else class="muted">{{ t('closet.orphan') }}</span>
          </span>
          <span class="hanger-name">{{ caption(c) }}</span>
          <span class="hanger-sub">{{ worn(c) ? t('room.on') : t(c.type === 'cape' ? 'dashboard.typeCape' : 'dashboard.typeSkin') }}</span>
        </button>
        <TileMenu :label="t('closet.more', { name: caption(c) })">
          <!-- 头像接口不收披风（422），披风格子不给这个按钮 -->
          <button v-if="c.type === 'skin' && c.textureId" :disabled="busyId === c.id" @click="setAsAvatar(c)">{{ t('closet.setAvatar') }}</button>
          <button :disabled="busyId === c.id" @click="renameEntry(c)">{{ t('closet.rename') }}</button>
          <button class="danger-ink" :disabled="busyId === c.id" @click="removeEntry(c)">{{ t('closet.remove') }}</button>
        </TileMenu>
      </li>
    </ul>
    <EmptyState
      v-else-if="!err"
      :text="tab === 'all' && !searched ? t('closet.empty') : t('closet.emptyFiltered')"
      :hint="t('closet.emptyHint')">
      <div class="row">
        <button @click="goto('upload')">{{ t('closet.goUpload') }}</button>
        <button class="secondary" @click="goto('skinlib')">{{ t('closet.goSkinlib') }}</button>
      </div>
    </EmptyState>
    <Pager :page="page" :pages="totalPages" :total="total" @update:page="goPage" />
  </section>
</template>

<style scoped>
.rack-head { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; }
.rack-head h2 { margin: 0 auto 0 0; font-size: var(--fs-l); }
.rack-search { flex: 0 1 280px; min-height: 40px; }
/* 这一行的高度一直留着，换装提示出现时架子不往下跳 */
.rack-who { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 12px; min-height: 56px; }
.roles { max-width: 100%; overflow-x: auto; scrollbar-width: none; }
.roles button { flex: none; }
.rack-note { display: flex; align-items: center; gap: 4px; margin-left: auto; font-size: var(--fs-s); font-weight: 600; }
.rack-note.bad { color: var(--danger-ink); }
.rack-note .good { color: var(--ok); }
.rack-note .ghost { flex: none; color: var(--jade); font-weight: 600; }
.closet-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(136px, 1fr)); gap: 12px; margin: 0; padding: 0; list-style: none; }
.hanger {
  position: relative; min-width: 0; min-height: 212px; border-radius: var(--r-m); corner-shape: squircle;
  background: var(--panel); box-shadow: inset 0 0 0 1px var(--line), var(--shadow);
}
.hanger.on { background: radial-gradient(70% 60% at 50% 40%, var(--spot), transparent), var(--panel); box-shadow: inset 0 0 0 2px var(--jade); }
.hanger-wear {
  width: 100%; height: 100%; display: flex; flex-direction: column; padding: 12px 8px 8px; border: 0; border-radius: inherit;
  background: none; color: var(--moon); text-align: center;
}
.hanger-wear:hover { background: var(--hover-wash); color: var(--moon); box-shadow: none; }
.hanger-wear:disabled { opacity: 1; cursor: default; }
.hanger-wear:disabled:hover { background: none; }
.hanger-pic { flex: 1; display: grid; place-items: center; min-height: 144px; }
.hanger-pic .fig { --fh: 144px; }
.hanger-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--fs-s); line-height: 24px; }
.hanger-sub { color: var(--muted); font-size: var(--fs-xs); font-weight: 400; line-height: 20px; }
.hanger.on .hanger-sub { color: var(--jade); font-weight: 700; }
@media (max-width: 760px) {
  .rack-head h2 { flex-basis: 100%; }
  .rack-search { flex: 1 1 140px; min-width: 0; }
  .rack-note { margin-left: 0; }
  .closet-grid { gap: 8px; }
  .hanger-pic { min-height: 128px; }
  .hanger-pic .fig { --fh: 128px; }
  .hanger { min-height: 196px; }
}
</style>
