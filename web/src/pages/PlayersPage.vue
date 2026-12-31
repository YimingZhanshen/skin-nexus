<script setup>
// PlayersPage — 自己的角色：建、改名、删（双确认）、换皮肤和披风。预览是服务端缩略图，
// 有多少角色都不占 WebGL；想看 3D 去更衣间。UUID 零漂移由后端保证（改名不碰 uuid_map.uuid）。
import { inject, ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api.js'
import { guard401 } from '../session.js'
import { confirmDialog, promptDialog } from '../dialog.js'
import PluginSlot from '../components/plugin/PluginSlot.vue'
import WearTexturePicker from '../components/WearTexturePicker.vue'
import { rememberRole } from '../composables/useWardrobe.js'

const { t } = useI18n()
const goto = inject('gotoView', null)

const players = ref([])
// While the material dialog is open: which character, which slot. The list it
// pages through is the wearable set (the closet), which is exactly what the
// server accepts — own uploads reach it because upload collects them, and
// migration 0022 collected the history.
const picker = ref(null) // { player, kind } while the dialog is open
const newName = ref('')
const err = ref('')
const ok = ref('')
// Every change is one-in-flight per account: a double-click used to send two
// texture changes, and a slow /me list could overwrite a fresher one.
const creating = ref(false)
const busyId = ref(0)
let reqSeq = 0

async function load() {
  const seq = ++reqSeq
  err.value = ''
  try {
    const p = await api.players()
    if (seq !== reqSeq) return
    players.value = p.players || []
  } catch (e) { if (seq === reqSeq && !guard401(e)) err.value = e.message }
}

async function createPlayer() {
  if (creating.value) return
  err.value = ''; ok.value = ''
  creating.value = true
  try {
    await api.createPlayer(newName.value)
    newName.value = ''
    ok.value = t('players.created')
    await load()
  } catch (e) { if (!guard401(e)) err.value = e.message } finally { creating.value = false }
}

function pid(p) { return p.ID ?? p.id }
function pname(p) { return p.Name || p.name }
function puuid(p) { return p.UUID || p.uuid || '' }

async function renamePlayer(p) {
  if (busyId.value) return
  const next = await promptDialog(t('players.renamePrompt', { name: pname(p) }), pname(p))
  if (next === null || next.trim() === '' || next.trim() === pname(p)) return
  err.value = ''; ok.value = ''
  busyId.value = pid(p)
  try {
    await api.renamePlayer(pid(p), next.trim())
    ok.value = t('players.renamed')
    await load()
  } catch (e) { if (!guard401(e)) err.value = e.message } finally { busyId.value = 0 }
}

// Double-confirm (blessing parity for irreversible actions): identity echo
// on the second prompt.
async function deletePlayer(p) {
  if (busyId.value) return
  if (!(await confirmDialog(t('players.deleteConfirm', { name: pname(p), id: pid(p) }), { danger: true }))) return
  if (!(await confirmDialog(t('players.deleteDouble', { name: pname(p) }), { danger: true }))) return
  err.value = ''; ok.value = ''
  busyId.value = pid(p)
  try {
    await api.deletePlayer(pid(p))
    ok.value = t('players.deleted')
    await load()
  } catch (e) { if (!guard401(e)) err.value = e.message } finally { busyId.value = 0 }
}

// currentTid reads the mounted material off the player payload. It used to be
// cross-checked against the loaded closet list, which was fine while that list
// was the whole closet and is wrong now that the dialog pages through it: an
// entry on page three would have made the character look undressed.
function currentTid(p, kind) {
  const raw = kind === 'cape' ? (p.CapeTID ?? p.capeTID) : (p.SkinTID ?? p.skinTID)
  return Number(raw || 0)
}

// What the row says about the mounted material. The payload carries no closet
// name (and the dialog only holds one page of it), so the content address is the
// honest label — the card preview above already shows what it looks like.
function mountedLabel(p, kind) {
  const tid = currentTid(p, kind)
  if (!tid) return t(kind === 'cape' ? 'dashboard.noCape' : 'dashboard.noSkin')
  const hash = kind === 'cape' ? (p.CapeHash || p.capeHash) : (p.SkinHash || p.skinHash)
  return '#' + tid + (hash ? ' · ' + String(hash).slice(0, 8) : '')
}

function openPicker(p, kind) {
  if (busyId.value) return
  picker.value = { player: p, kind }
}
function closePicker() { picker.value = null }

async function pickTexture(v) {
  const cur = picker.value
  if (!cur) return
  const p = cur.player
  const kind = cur.kind
  picker.value = null
  err.value = ''; ok.value = ''
  busyId.value = pid(p)
  try {
    if (kind === 'skin') await api.setSkin(pid(p), v)
    else await api.setCape(pid(p), v)
    ok.value = t('players.textureSet')
  } catch (ex) { if (!guard401(ex)) err.value = ex.message }
  finally { busyId.value = 0; try { await load() } catch (ex) { if (!guard401(ex)) err.value = ex.message } }
}

// 带着这个角色去更衣间
function dressUp(p) {
  rememberRole(pid(p))
  goto('dashboard')
}

onMounted(load)
</script>

<template>
  <div class="card">
    <h2 style="margin-top: 0;">{{ t('players.title', { count: players.length }) }}</h2>
    <p class="muted">{{ t('players.hint') }}</p>
    <div class="row">
      <input v-model="newName" :placeholder="t('dashboard.newPlayerName')" :aria-label="t('dashboard.newPlayerName')" style="max-width: 220px;" @keyup.enter="createPlayer" />
      <button :disabled="creating" @click="createPlayer">{{ creating ? t('common.pleaseWait') : t('dashboard.createPlayer') }}</button>
    </div>
    <span class="field-hint">{{ t('players.nameRule') }}</span>
    <div class="error" role="alert" v-if="err">{{ err }}</div>
    <div class="success" role="status" v-if="ok">{{ ok }}</div>
    <div class="player-grid" v-if="players.length">
      <article class="player-card" v-for="p in players" :key="pid(p)">
        <div class="pc-preview">
          <span v-if="p.SkinPreviewURL" class="fig"><img :src="p.SkinPreviewURL" alt="" loading="lazy" decoding="async" /></span>
          <span v-else class="muted">{{ t('players.noSkin') }}</span>
        </div>
        <div class="pc-body">
          <h3 class="pc-name" :title="pname(p)">{{ pname(p) }}</h3>
          <div class="pc-meta">
            <span class="muted">PID {{ pid(p) }}</span>
            <code class="uuid" :title="puuid(p)">{{ puuid(p) }}</code>
          </div>
          <div class="pc-field">
            <span>{{ t('dashboard.colSkin') }}</span>
            <button class="secondary" :disabled="busyId === pid(p)" @click="openPicker(p, 'skin')">
              {{ t('players.pickSkin') }}
            </button>
            <span class="muted pc-mounted">{{ mountedLabel(p, 'skin') }}</span>
          </div>
          <div class="pc-field">
            <span>{{ t('dashboard.colCape') }}</span>
            <button class="secondary" :disabled="busyId === pid(p)" @click="openPicker(p, 'cape')">
              {{ t('players.pickCape') }}
            </button>
            <span class="muted pc-mounted">{{ mountedLabel(p, 'cape') }}</span>
          </div>
          <button @click="dressUp(p)">{{ t('players.wear') }}</button>
          <div class="pc-actions">
            <button class="secondary" :disabled="busyId === pid(p)" @click="renamePlayer(p)">{{ t('players.rename') }}</button>
            <button class="secondary danger-outline" :disabled="busyId === pid(p)" @click="deletePlayer(p)">{{ t('common.delete') }}</button>
          </div>
        </div>
      </article>
    </div>
    <p class="muted" v-else>{{ t('players.empty') }}</p>
    <PluginSlot slot="player.card.footer" />
  </div>

  <WearTexturePicker
    :open="!!picker"
    :type="picker ? picker.kind : 'skin'"
    :texture-id="picker ? currentTid(picker.player, picker.kind) : 0"
    @close="closePicker"
    @pick="pickTexture"
  />
</template>

<style scoped>
.player-grid {
  display: grid; gap: 12px; margin-top: 12px;
  grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
}
.player-card {
  border: 1px solid var(--border); border-radius: var(--r-m);
  background: var(--panel); overflow: hidden; display: flex; flex-direction: column;
}
.pc-preview {
  display: flex; justify-content: center; align-items: center;
  background: radial-gradient(60% 60% at 50% 45%, var(--spot), transparent), var(--hover-wash); padding: 16px 0; min-height: 240px;
}
.pc-preview .fig { --fh: 208px; }
.pc-body { padding: 12px 12px 12px; display: flex; flex-direction: column; gap: 8px; }
.pc-name { margin: 0; font-size: var(--fs-m); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pc-meta { display: flex; flex-direction: column; gap: 2px; font-size: var(--fs-xs); }
/* A 32-char UUID has no break points; side by side with PID it wrapped into
   "PID 1 / 2". Stacked plus break-all keeps both readable. */
.uuid { font-size: var(--fs-xs); word-break: break-all; line-height: 1.35; }
.pc-field { display: flex; flex-direction: column; gap: 4px; margin: 0; font-size: var(--fs-xs); color: var(--muted); }
.pc-field button { width: 100%; font-size: var(--fs-s); }
.pc-mounted { font-family: var(--mono, ui-monospace, monospace); }
.pc-actions { display: flex; gap: 8px; margin-top: 2px; }
.pc-actions button { flex: 1; }
</style>
