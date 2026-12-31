// stage.js — 合影的几何和出图，不依赖 Vue，也不碰网络。
//
// 场景是一张图加几个站位（脚底在图上的比例坐标、那个位置的人有多高）。这里把「整张图」
// 换算成「取景框」：按画幅裁一块，保证所有站位都在里面，再把站位换算成框内的百分比。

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

// 取景框，图片像素坐标。底边对齐图片底边（人站在地上），左右以站位为中心。
export function frameOf(W, H, ratio, spots, zoom = 0) {
  const xs = spots.map((s) => s.x)
  const lo = Math.min(...xs), hi = Math.max(...xs)
  let w = (zoom || 1) * H * ratio
  w = Math.max(w, (hi - lo + 0.2) * W) // 两侧各留一个人的余地
  w = Math.min(w, W, H * ratio)
  const h = w / ratio
  const x = Math.min(Math.max(0, ((lo + hi) / 2) * W - w / 2), W - w)
  return { x, y: H - h, w, h }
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
