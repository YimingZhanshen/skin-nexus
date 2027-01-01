<script setup>
// SkinPreview — 一个角色的 3D 舞台（skinview3d）。
//
// 一页最多放一个：浏览器大约只给十几个 WebGL 上下文，超了会把最早的丢掉，列表里
// 就出现白卡片。列表一律用服务端缩略图，见 .fig（shell.css）。
//
// 三种情况画静态图，页面不用自己判断：没有 WebGL、上下文创建失败、上下文中途丢失
// （丢失后浏览器恢复了就自动换回 3D）。滚出视野或切到后台时停掉渲染循环。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

const props = defineProps({
  url: { type: String, default: '' },
  capeUrl: { type: String, default: '' },
  modelType: { type: String, default: 'default' },
  width: { type: Number, default: 128 },
  height: { type: Number, default: 192 },
  // 跟着父元素的尺寸走，width / height 不再起作用
  fluid: { type: Boolean, default: false },
  // 服务端预览图（左背面右正面）；没有 3D 时露它的正面，不给就平铺原图
  poster: { type: String, default: '' },
  label: { type: String, default: '' },
  pose: { type: String, default: 'none' }, // none | idle | walk | run
  spin: { type: Boolean, default: true },
  zoom: { type: Number, default: 0.7 },
})
const emit = defineEmits(['gl-unavailable'])
const box = ref(null)
const canvas = ref(null)
const glLost = ref(false) // 这台机器没有可用的 WebGL
const interrupted = ref(false) // 上下文暂时丢失
const flat = computed(() => glLost.value || interrupted.value)
let viewer = null
let lib = null
let ro = null
let io = null
let onScreen = true
let gone = false

const still = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches

function webglOK() {
  try {
    const probe = document.createElement('canvas')
    const gl = probe.getContext('webgl2') || probe.getContext('webgl')
    if (!gl) return false
    // 探测用的上下文也占名额，用完马上还回去
    gl.getExtension('WEBGL_lose_context')?.loseContext()
    return true
  } catch { return false }
}

function giveUp() {
  viewer = null
  glLost.value = true
  emit('gl-unavailable')
}

function pace() {
  if (viewer) viewer.renderPaused = !onScreen || document.hidden || interrupted.value
}
function fit() {
  if (!viewer || !props.fluid || !box.value) return
  const { clientWidth: w, clientHeight: h } = box.value
  if (w && h && (w !== viewer.width || h !== viewer.height)) viewer.setSize(w, h)
}
function act() {
  if (!viewer) return
  viewer.autoRotate = props.spin && !still()
  const Move = { idle: lib.IdleAnimation, walk: lib.WalkingAnimation, run: lib.RunningAnimation }[props.pose]
  viewer.animation = Move && !still() ? new Move() : null
}

async function ensureViewer() {
  if (viewer || glLost.value || !canvas.value) return
  if (!webglOK()) { giveUp(); return }
  try {
    lib = await import('skinview3d')
    if (gone || viewer || !canvas.value) return
    const w = props.fluid ? box.value.clientWidth || props.width : props.width
    const h = props.fluid ? box.value.clientHeight || props.height : props.height
    viewer = new lib.SkinViewer({ canvas: canvas.value, width: w, height: h, zoom: props.zoom })
    viewer.playerModelType = props.modelType === 'slim' ? 'slim' : 'default'
    viewer.controls.enableZoom = false // 滚轮留给页面
    act()
    pace()
  } catch {
    // 探测能过、真建上下文仍可能失败（驱动黑名单、名额用尽、无头环境）
    giveUp()
  }
}

async function dress() {
  await ensureViewer()
  if (!viewer) return
  const model = props.modelType === 'slim' ? 'slim' : 'default'
  if (props.url) {
    const asked = props.url
    try {
      await viewer.loadSkin(asked, { model })
      // 连着换两件时，先发的那张后到也不能盖掉后选的
      if (viewer && asked !== props.url) return dress()
    } catch { /* 图坏了就保持上一身 */ }
  } else viewer.loadSkin(null)
  await showCape()
}
// loadCape(null) 就是脱下：刚摘掉披风的角色不能还披着上一件
async function showCape() {
  if (!viewer) return
  if (!props.capeUrl) { viewer.loadCape(null); return }
  try { await viewer.loadCape(props.capeUrl) } catch { /* 同上 */ }
}

function onLost() { interrupted.value = true; pace() }
function onRestored() { interrupted.value = false; pace(); dress() }

onMounted(() => {
  canvas.value.addEventListener('webglcontextlost', onLost)
  canvas.value.addEventListener('webglcontextrestored', onRestored)
  document.addEventListener('visibilitychange', pace)
  io = new IntersectionObserver((list) => { onScreen = list[list.length - 1].isIntersecting; pace() })
  io.observe(box.value)
  if (props.fluid) { ro = new ResizeObserver(fit); ro.observe(box.value) }
  dress()
})
watch(() => [props.url, props.modelType], dress)
watch(() => props.capeUrl, showCape)
watch(() => [props.pose, props.spin], act)
onBeforeUnmount(() => {
  gone = true
  document.removeEventListener('visibilitychange', pace)
  if (io) io.disconnect()
  if (ro) ro.disconnect()
  if (viewer) { viewer.dispose(); viewer = null }
})
</script>

<template>
  <span ref="box" class="skin-view" :class="{ fluid }" :style="fluid ? undefined : { width: width + 'px', height: height + 'px' }">
    <canvas v-show="!flat" ref="canvas" :role="label ? 'img' : undefined" :aria-label="label || undefined" :aria-hidden="label ? undefined : 'true'"></canvas>
    <template v-if="flat">
      <span v-if="poster" class="fig"><img :src="poster" :alt="label" /></span>
      <img v-else-if="url" class="sheet" :src="url" :alt="label" />
    </template>
  </span>
</template>

<style scoped>
.skin-view { position: relative; display: grid; place-items: center; }
.skin-view.fluid { position: absolute; inset: 0; --fh: 72%; }
.skin-view canvas { display: block; background: transparent; cursor: grab; touch-action: pan-y; }
.skin-view canvas:active { cursor: grabbing; }
.skin-view .fig { --fh: 100%; width: auto; aspect-ratio: 1 / 2; max-height: 100%; }
.skin-view.fluid .fig { height: 72%; }
.skin-view .sheet { width: 100%; height: 100%; object-fit: contain; image-rendering: pixelated; }
</style>
