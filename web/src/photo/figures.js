// figures.js — 把一个人画成透明底的图，给合影用。
//
// 全页只开一个 WebGL 上下文，几个人排队画，画完存成普通画布：浏览器给的上下文有限，
// 一人一个很快就会被回收。没有 WebGL、或皮肤跨域读不到时，退回服务端缩略图的正面。
import { TURNS } from '../composables/useGroupPhoto.js'
import { loadPicture } from './stage.js'

const W = 640, H = 800
const FOV = 12 // 窄视角，接近平行投影，换位置不变形
const ZOOM = 0.72 // 头脚各留一截，举手不会出框

const ARMS = {
  stand: { right: -0.06, left: 0.06 },
  wave: { right: -2.6, left: 0.08 },
  cheer: { right: -2.75, left: 2.75 },
}

export function createFigures() {
  let viewer = null
  let broken = false
  let gone = false
  let chain = Promise.resolve()
  const cache = new Map()

  async function open() {
    if (viewer || broken) return viewer
    try {
      const lib = await import('skinview3d')
      if (gone) return null
      viewer = new lib.SkinViewer({
        canvas: document.createElement('canvas'), width: W, height: H,
        pixelRatio: 1, fov: FOV, zoom: ZOOM, renderPaused: true, enableControls: false,
      })
    } catch { broken = true }
    return viewer
  }

  async function shoot(who) {
    const v = await open()
    if (!v) return null
    try {
      await v.loadSkin(who.skin, { model: who.slim ? 'slim' : 'default' })
      if (who.cape) await v.loadCape(who.cape).catch(() => v.loadCape(null))
      else v.loadCape(null)
      if (gone) return null
      const p = v.playerObject
      const arms = ARMS[who.pose] || ARMS.stand
      p.resetJoints()
      p.skin.rightArm.rotation.z = arms.right
      p.skin.leftArm.rotation.z = arms.left
      p.rotation.y = TURNS[who.turn] || 0
      v.render()
      const out = document.createElement('canvas')
      out.width = W
      out.height = H
      out.getContext('2d').drawImage(v.canvas, 0, 0)
      // 相机对着身体正中，脚底在它下方 16 格
      const perUnit = H / 2 / (Math.tan((FOV * Math.PI) / 360) * v.camera.position.length())
      return { image: out, tall: 32 * perUnit, feetX: W / 2, feetY: H / 2 + 16 * perUnit }
    } catch { return null }
  }

  // /preview 左半是背面、右半是正面，四周留了 1.5 格白边
  async function still(who) {
    const got = who.preview ? await loadPicture(who.preview) : null
    if (!got) return null
    const { img } = got
    const half = Math.floor(img.naturalWidth / 2)
    const out = document.createElement('canvas')
    out.width = half
    out.height = img.naturalHeight
    out.getContext('2d').drawImage(img, half, 0, half, out.height, 0, 0, half, out.height)
    return { image: out, tall: out.height * 0.92, feetX: half / 2, feetY: out.height * 0.96 }
  }

  return {
    // 画不出来返回 null，由页面说明原因
    draw(who) {
      const key = [who.skin, who.cape, who.slim, who.pose, who.turn].join(' ')
      if (!cache.has(key)) {
        const job = chain.then(async () => (await shoot(who)) || still(who))
        chain = job.catch(() => null)
        cache.set(key, job.catch(() => null))
        // 失败不记住，换回来再点一次还有机会
        cache.get(key).then((fig) => { if (!fig) cache.delete(key) })
      }
      return cache.get(key)
    },
    dispose() {
      gone = true
      cache.clear()
      if (viewer) { viewer.dispose(); viewer = null }
    },
  }
}
