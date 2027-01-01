<script setup>
// PhotoPage — 场景合影。先看景，再请人：默认没有人，点「+」打开选皮抽屉。
//
// 场景由站点设置或启用中的主题包提供（site-config 的 group_photo.scenes），一个都没有时
// 画站内自带的布景。屏幕上看到的这张画布就是保存下来的那张图，没有第二套出图逻辑。
import { computed, inject, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useGroupPhoto } from '../composables/useGroupPhoto.js'
import { createFigures } from '../photo/figures.js'
import { RATIOS, cutOf, exportPNG, frameOf, loadPicture, pictureOf, seatIn, spotsOf } from '../photo/stage.js'
import EmptyState from '../components/EmptyState.vue'
import PhotoPicker from '../components/PhotoPicker.vue'
import SkyPicker from '../components/shell/SkyPicker.vue'
import { drawLandscape } from '../photo/landscape.js'

const { t } = useI18n()
const emit = defineEmits(['login'])
const siteConf = inject('siteConfig', null)
const user = inject('sessionUser', null)
const conf = computed(() => (siteConf && siteConf.value.group_photo) || null)
const member = computed(() => !!(user && user.value))

// ---- 场景 ----
const scenes = computed(() => {
  const list = (conf.value && conf.value.scenes) || []
  return list.length ? list : [{ name: t('photo.builtin'), images: {}, builtin: true }]
})
const sceneAt = ref(0)
const scene = computed(() => scenes.value[sceneAt.value] || scenes.value[0])
// 位置和人数都跟着场景的站位走：画面上有几个站位，就只能请几个人
const { row, waiting, undo, people, free, put, move, remove, clear, takeBack } = useGroupPhoto(computed(() => spotsOf(scene.value).length))
const ratio = ref(window.matchMedia('(max-width: 760px)').matches ? 'square' : 'wide')
const root = document.documentElement
const sky = ref(root.getAttribute('data-sky') || '')
const picture = computed(() => pictureOf(scene.value, sky.value))
// 这个场景没有当前天色的图时说一声，免得以为没切成功
const skyNote = computed(() => (sky.value && !scene.value.builtin && picture.value.sky && picture.value.sky !== 'any' && picture.value.sky !== sky.value
  ? t('photo.skyMissing', { want: t('sky.' + sky.value), used: t('sky.' + picture.value.sky) }) : ''))
const thumbOf = (s) => pictureOf(s, sky.value).url

// ---- 画 ----
const canvas = ref(null)
const holds = ref([]) // 每个位置在画面里的位置，按钮照着它摆
const blocked = ref(false) // 背景来自没有放行跨域的网站：能看不能存
const err = ref('')
const drawing = ref(false)
const figures = createFigures()
const LONG = 1600
let turn = 0
let gone = false

const TINT = { dusk: 'rgba(255, 140, 60, .16)', night: 'rgba(18, 14, 48, .46)', rain: 'rgba(60, 78, 100, .24)' }

// 人像先在小画布上染一层天色，再贴到场景里，不然夜里的人会像剪上去的
function tinted(fig, tone) {
  if (!TINT[tone]) return fig.image
  const c = document.createElement('canvas')
  c.width = fig.image.width
  c.height = fig.image.height
  const x = c.getContext('2d')
  x.drawImage(fig.image, 0, 0)
  x.globalCompositeOperation = 'source-atop'
  x.fillStyle = TINT[tone]
  x.fillRect(0, 0, c.width, c.height)
  return c
}

// 图片盖不满取景框时垫在下面的底色：同一张图缩到很小再铺满，等于一层模糊
function backfill(x, img, w, h) {
  const c = document.createElement('canvas')
  c.width = 24
  c.height = Math.max(1, Math.round((24 * img.naturalHeight) / img.naturalWidth))
  c.getContext('2d').drawImage(img, 0, 0, c.width, c.height)
  const k = Math.max(w / c.width, h / c.height)
  x.imageSmoothingQuality = 'high'
  x.drawImage(c, (w - c.width * k) / 2, (h - c.height * k) / 2, c.width * k, c.height * k)
}

async function draw() {
  if (!conf.value) return
  const my = ++turn
  drawing.value = true
  const s = scene.value
  const shot = picture.value
  const who = row.value
  const [back, ...figs] = await Promise.all([
    s.builtin ? null : loadPicture(shot.url),
    ...who.map((p) => (p ? figures.draw(p) : null)),
  ])
  if (gone || my !== turn || !canvas.value) return
  drawing.value = false
  const missing = who.filter((p, i) => p && !figs[i]).map((p) => p.name)
  err.value = !s.builtin && !back ? t('photo.sceneFailed') : missing.length ? t('photo.skinFailed', { name: missing.join('、') }) : ''
  blocked.value = !!(back && back.blocked)

  const w = LONG
  const h = Math.round(w / RATIOS[ratio.value])
  const IW = back ? back.img.naturalWidth : 1600
  const IH = back ? back.img.naturalHeight : 1200
  const spots = spotsOf(s)
  const f = frameOf(IW, IH, RATIOS[ratio.value], spots, s.zoom)
  // 每次换一张新画布的内容：改尺寸会清空像素，也清掉上一张跨域图留下的污点
  const c = canvas.value
  c.width = w
  c.height = h
  const x = c.getContext('2d')
  if (back) {
    const cut = cutOf(IW, IH, f, w, h)
    if (!cut.full) backfill(x, back.img, w, h)
    x.drawImage(back.img, cut.sx, cut.sy, cut.sw, cut.sh, cut.dx, cut.dy, cut.dw, cut.dh)
  } else drawLandscape(x, w, h)
  const placed = spots.map((p) => seatIn(f, IW, IH, p))
  holds.value = placed
  const tone = s.builtin ? sky.value : shot.sky
  placed.map((p, i) => ({ p, fig: figs[i] })).filter((o) => o.fig).sort((a, b) => a.p.y - b.p.y).forEach(({ p, fig }) => {
    const tall = p.h * h
    const k = tall / fig.tall
    const fx = p.x * w, fy = p.y * h
    x.save()
    x.translate(fx, fy)
    x.scale(1, 0.24)
    const g = x.createRadialGradient(0, 0, 0, 0, 0, tall * 0.3)
    g.addColorStop(0, 'rgba(0, 0, 0, .42)')
    g.addColorStop(1, 'rgba(0, 0, 0, 0)')
    x.fillStyle = g
    x.fillRect(-tall, -tall, tall * 2, tall * 2)
    x.restore()
    x.drawImage(tinted(fig, tone), fx - fig.feetX * k, fy - fig.feetY * k, fig.image.width * k, fig.image.height * k)
  })
}
watch([scene, picture, ratio, row, sky, conf], draw)
function onSky() { sky.value = root.getAttribute('data-sky') || '' }
onMounted(() => { window.addEventListener('skin:sky', onSky); draw() })
onBeforeUnmount(() => { gone = true; window.removeEventListener('skin:sky', onSky); figures.dispose() })

const pct = (v) => (v * 100).toFixed(2) + '%'
// 站着人时按钮罩住整个人，空位时是脚下的一个「+」
const holdStyle = (p, i) => (row.value[i]
  ? { left: pct(p.x), top: pct(p.y - p.h), height: pct(p.h), width: pct((p.h * 0.55) / RATIOS[ratio.value]) }
  : { left: pct(p.x), top: pct(p.y) })
const label = computed(() => t('photo.canvas', {
  scene: scene.value.name, n: people.value,
  names: row.value.filter(Boolean).map((s) => s.name).join('、') || t('photo.nobody'),
}))

// ---- 抽屉 ----
const seat = ref(-1)
function openSeat(i) {
  seat.value = i
  // 手机上抽屉占下半屏（52dvh），把照片的底边滚到抽屉上沿，人和脚都看得见
  if (window.matchMedia('(max-width: 760px)').matches) window.scrollBy(0, canvas.value.getBoundingClientRect().bottom - window.innerHeight * 0.48)
}
function removeSeat(i) { seat.value = -1; remove(i) }

// ---- 保存 ----
const saving = ref(false)
const saveErr = ref('')
async function save() {
  if (!people.value) { openSeat(Math.max(0, free.value)); return }
  saving.value = true
  saveErr.value = ''
  const { blob, reason } = await exportPNG(canvas.value)
  saving.value = false
  if (!blob) { saveErr.value = t(reason === 'blocked' ? 'photo.saveBlocked' : 'photo.saveFailed'); return }
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob)
  a.download = `${t('nav.photo')}-${scene.value.name}.png`.replace(/[\\/:*?"<>|]/g, '_')
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 5000)
}
watch([scene, ratio, row, sky], () => { saveErr.value = '' })
</script>

<template>
  <EmptyState v-if="!conf" :text="t('photo.closed')" :hint="user && user.permission > 0 ? t('photo.closedHint') : ''" />
  <div v-else class="photo">
    <section class="ph-stage" :aria-label="t('photo.stage')">
      <div class="ph-shot" :class="ratio">
        <canvas ref="canvas" role="img" :aria-label="label"></canvas>
        <span class="ph-where nameplate">{{ scene.name }}<template v-if="scene.note"> · {{ scene.note }}</template></span>
        <button v-for="(p, i) in holds.slice(0, row.length)" :key="i" type="button" class="ph-hold" :class="{ taken: row[i], on: seat === i }" :style="holdStyle(p, i)"
                :aria-label="row[i] ? t('photo.changeWho', { name: row[i].name }) : t('photo.addAt', { n: i + 1 })" @click="openSeat(i)"><span v-if="!row[i]" aria-hidden="true">+</span></button>
      </div>
      <p v-if="!people" class="muted">{{ t('photo.start', { n: row.length }) }}</p>
      <p v-if="waiting.length" class="muted">{{ t('photo.waiting', { n: row.length, names: waiting.map((s) => s.name).join('、') }) }}</p>
      <p v-if="skyNote && !err" class="muted">{{ skyNote }}</p>
      <p v-if="blocked" class="muted">{{ t('photo.blockedNote') }}</p>
      <p v-if="err || saveErr" class="error" role="alert">{{ saveErr || err }}</p>
      <div v-if="scenes.length > 1" class="ph-film" role="group" :aria-label="t('photo.scenes')">
        <button v-for="(s, i) in scenes" :key="i" type="button" class="ph-cam" :aria-pressed="s === scene ? 'true' : 'false'" @click="sceneAt = i">
          <img :src="thumbOf(s)" alt="" loading="lazy" decoding="async" /><span>{{ s.name }}</span>
        </button>
      </div>
    </section>
    <aside class="ph-desk">
      <h1>{{ t('nav.photo') }}</h1>
      <div class="ph-row"><h2>{{ t('photo.who') }}</h2><button v-if="people || waiting.length" type="button" class="ghost" @click="clear">{{ t('photo.clear') }}</button></div>
      <ul class="ph-seats">
        <li v-for="(s, i) in row" :key="i">
          <button type="button" class="ph-seat" :aria-label="s ? t('photo.changeWho', { name: s.name }) : t('photo.addAt', { n: i + 1 })" @click="openSeat(i)">
            <span v-if="s" class="fig" :class="{ flat: !s.preview }"><img :src="s.preview || s.skin" alt="" /></span><span v-else class="ph-plus" aria-hidden="true">+</span>
            <span class="ph-name">{{ s ? s.name : t('photo.add') }}</span>
          </button>
          <button v-if="s" type="button" class="secondary small" :aria-label="t('photo.removeWho', { name: s.name })" @click="removeSeat(i)">{{ t('photo.remove') }}</button>
        </li>
      </ul>
      <div class="ph-undo" role="status"><template v-if="undo"><span>{{ undo.name ? t('photo.removed', { name: undo.name }) : t('photo.cleared') }}</span><button type="button" class="secondary small" @click="takeBack">{{ t('photo.undo') }}</button></template></div>
      <SkyPicker />
      <div class="seg" role="group" :aria-label="t('photo.shape')">
        <button v-for="(v, k) in RATIOS" :key="k" type="button" :aria-pressed="ratio === k ? 'true' : 'false'" @click="ratio = k">{{ t('photo.shapes.' + k) }}</button>
      </div>
      <button type="button" class="ph-save" :disabled="saving || drawing" @click="save">{{ people ? t('photo.save') : t('photo.pickFirst') }}</button>
    </aside>
    <PhotoPicker :open="seat >= 0" :who="row[seat] || null" :member="member" @close="seat = -1" @pick="put(seat, $event)"
                 @change="move(seat, $event)" @remove="removeSeat(seat)" @login="emit('login')" />
  </div>
</template>

<style scoped>
.photo { display: grid; grid-template-columns: minmax(0, 1fr) 320px; gap: 24px; align-items: start; }
.ph-stage { min-width: 0; }
.ph-stage > p { margin: 8px 0 0; }
.ph-shot { position: relative; overflow: hidden; border-radius: var(--r-l); background: var(--panel-2); }
.ph-shot.wide { aspect-ratio: 3 / 2; max-height: 76vh; margin: 0 auto; }
.ph-shot.square { aspect-ratio: 1; max-height: 76vh; margin: 0 auto; }
.ph-shot canvas { display: block; width: 100%; height: 100%; }
.ph-where { position: absolute; left: 12px; top: 12px; max-width: calc(100% - 24px); box-sizing: border-box; }
.ph-hold {
  position: absolute; display: grid; place-items: center; width: 44px; height: 44px; min-height: 0; padding: 0; transform: translate(-50%, -50%);
  border: 2px solid #ffffff; border-radius: 50%; background: rgba(11, 15, 26, .6); box-shadow: none; color: #ffffff; font-size: 24px; line-height: 1;
}
.ph-hold:hover { background: rgba(11, 15, 26, .82); color: #ffffff; box-shadow: none; }
.ph-hold.taken { transform: translateX(-50%); border-color: transparent; border-radius: var(--r-m); background: none; }
.ph-hold.taken:hover, .ph-hold.taken.on, .ph-hold.taken:focus-visible { border-color: #ffffff; background: none; }
.ph-film { display: flex; gap: 8px; margin-top: 12px; padding: 2px; overflow-x: auto; }
.ph-cam { flex: none; width: 136px; padding: 4px; border: 2px solid transparent; border-radius: var(--r-m); background: none; box-shadow: none; color: var(--text); font-size: var(--fs-s); }
.ph-cam:hover { background: var(--hover-wash); box-shadow: none; }
.ph-cam[aria-pressed="true"] { border-color: var(--jade); }
.ph-cam img { display: block; width: 100%; height: 72px; margin-bottom: 4px; object-fit: cover; border-radius: var(--r-s); background: var(--panel-2); }
.ph-cam span { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ph-desk { display: flex; flex-direction: column; align-items: stretch; gap: 12px; }
.ph-desk h1 { margin: 0; font-size: var(--fs-xl); }
.ph-desk h2 { flex: 1; margin: 0; font-size: var(--fs-m); }
.ph-row { display: flex; align-items: center; min-height: 32px; }
.ph-seats { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 8px; margin: 0; padding: 0; list-style: none; }
.ph-seats li { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.ph-seat {
  --fh: 104px; display: flex; flex-direction: column; align-items: center; justify-content: flex-end; gap: 4px; min-width: 0; height: 148px; padding: 8px 4px;
  border: 1px solid var(--line-strong); border-radius: var(--r-m); background: var(--panel); box-shadow: none; color: var(--text);
}
.ph-seat:hover { background: var(--hover-wash); box-shadow: none; }
.ph-plus { display: grid; place-items: center; width: 32px; height: 32px; margin: auto; border: 1px solid var(--jade); border-radius: 50%; color: var(--jade); font-size: 20px; line-height: 1; }
.ph-name { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--fs-xs); font-weight: 600; }
.ph-undo { display: flex; align-items: center; gap: 8px; min-height: 32px; font-size: var(--fs-s); }
.ph-undo span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ph-desk .skies, .ph-desk .seg { display: flex; }
.ph-desk .skies :deep(button), .ph-desk .seg button { flex: 1; padding: 0 4px; }
.ph-save { min-height: 48px; }
@media (max-width: 1023px) {
  .photo { grid-template-columns: minmax(0, 1fr); gap: 16px; }
}
</style>
