// stage.js — 合影的几何和出图，不依赖 Vue，也不碰网络。
//
// 场景是一张图加几个站位（脚底在图上的比例坐标、那个位置的人有多高）。这里把「整张图」
// 换算成「取景框」：按画幅裁一块，保证站在那里的人从头到脚都在里面，再把站位换算成框内的
// 百分比。图片不够大时取景框会超出图片，多出来的地方由页面用同一张图的模糊底色补上。

export const RATIOS = { wide: 3 / 2, square: 1 }
export const DEFAULT_SPOTS = [{ x: 0.36, y: 0.9, h: 0.42 }, { x: 0.5, y: 0.94, h: 0.45 }, { x: 0.64, y: 0.9, h: 0.42 }]
export const SEATS = 3

export function spotsOf(scene) {
  const own = scene && Array.isArray(scene.spots) ? scene.spots.slice(0, SEATS) : []
  return own.length ? own : DEFAULT_SPOTS
}

// 这个天色有图就用；没有就用「任何天色」那张，再没有就拿第一张，并说明用的是哪个天色。
export function pictureOf(scene, sky) {
  const images = (scene && scene.images) || {}
  if (images[sky]) return { url: images[sky], sky }
  if (images.any) return { url: images.any, sky: 'any' }
  const first = ['day', 'dusk', 'rain', 'night'].find((k) => images[k])
  return first ? { url: images[first], sky: first } : { url: '', sky: '' }
}

// 一个人占多大地方，按身高算：挥手、举手时胳膊会伸到头顶上方和两侧
const ARM = 0.4, HEAD = 1.1, FOOT = 0.03
const clamp = (v, lo, hi) => Math.min(Math.max(v, lo), hi)

// 所有站位都站满时，整排人占的范围，图片像素坐标
export function groupBox(W, H, spots) {
  return {
    left: Math.min(...spots.map((s) => s.x * W - s.h * H * ARM)),
    right: Math.max(...spots.map((s) => s.x * W + s.h * H * ARM)),
    top: Math.min(...spots.map((s) => (s.y - s.h * HEAD) * H)),
    bottom: Math.max(...spots.map((s) => (s.y + s.h * FOOT) * H)),
  }
}

// 取景框，图片像素坐标。底边对齐图片底边（人站在地上），左右以站位为中心。
// 图片里裁不出容得下整排人的一块时，宁可超出图片，也不裁人。
export function frameOf(W, H, ratio, spots, zoom = 0) {
  const xs = spots.map((s) => s.x)
  const lo = Math.min(...xs), hi = Math.max(...xs)
  let w = (zoom || 1) * H * ratio
  w = Math.max(w, (hi - lo + 0.2) * W) // 两侧各留一个人的余地
  w = Math.min(w, W, H * ratio)
  const box = groupBox(W, H, spots)
  const floor = Math.max(H, box.bottom)
  w = Math.max(w, box.right - box.left, (floor - box.top) * ratio)
  const h = w / ratio
  // 先尽量待在图片里（比图片还大就居中），再保证整排人都在框内
  const x = w > W ? (W - w) / 2 : clamp(((lo + hi) / 2) * W - w / 2, 0, W - w)
  const y = h > H ? (H - h) / 2 : H - h
  return { x: clamp(x, box.right - w, box.left), y: clamp(y, box.bottom - h, box.top), w, h }
}

// 取景框和图片重叠的那块：从图片的哪里取（s 开头），画到成品的哪里（d 开头）。
// full 为假就是盖不满，要先垫底色。
export function cutOf(W, H, frame, w, h) {
  const sx = Math.max(0, frame.x), sy = Math.max(0, frame.y)
  const sw = Math.min(W, frame.x + frame.w) - sx, sh = Math.min(H, frame.y + frame.h) - sy
  const kx = w / frame.w, ky = h / frame.h
  const cut = { sx, sy, sw, sh, dx: (sx - frame.x) * kx, dy: (sy - frame.y) * ky, dw: sw * kx, dh: sh * ky }
  return { ...cut, full: cut.dw > w - 0.5 && cut.dh > h - 0.5 }
}

// 站位在取景框里的位置，全是 0–1 的比例；按钮和画布用同一份，永远对得上。
export function seatIn(frame, W, H, spot) {
  return { x: (spot.x * W - frame.x) / frame.w, y: (spot.y * H - frame.y) / frame.h, h: (spot.h * H) / frame.h }
}

// 跨域图片没有放行时，画布能看不能导出，toBlob 会同步抛 SecurityError。结果一律走
// 返回值，调用方只管把原因说给人听。
export function exportPNG(canvas) {
  return new Promise((resolve) => {
    try {
      canvas.toBlob((blob) => resolve(blob ? { blob } : { reason: 'failed' }), 'image/png')
    } catch (e) {
      resolve({ reason: e && e.name === 'SecurityError' ? 'blocked' : 'failed' })
    }
  })
}

// 先按跨域规则读（读得到才存得了图）；对方没放行就退回普通读取，至少还能看。
// 返回 { img, blocked }，两次都读不到返回 null。
export async function loadPicture(url, makeImage = () => new Image()) {
  const read = (cors) => new Promise((resolve) => {
    const img = makeImage()
    if (cors) img.crossOrigin = 'anonymous'
    img.onload = () => resolve(img)
    img.onerror = () => resolve(null)
    img.src = url
  })
  const clean = await read(true)
  if (clean) return { img: clean, blocked: false }
  const plain = await read(false)
  return plain ? { img: plain, blocked: true } : null
}
