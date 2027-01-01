// landscape.js — 站内自带的布景画到画布上：没有配置场景时合影也能用。轮廓和配色跟
// SkyScene.vue、theme-sky.css 是同一套，四种天色跟着令牌走，不带任何位图。
import { LAYERS } from '../components/skyLayers.js'

export function drawLandscape(x, w, h) {
  const css = getComputedStyle(document.documentElement)
  const tone = (name, fallback) => {
    x.fillStyle = fallback
    x.fillStyle = css.getPropertyValue(name).trim() || fallback // 画布认不出的写法会被忽略，留着备用色
    return x.fillStyle
  }
  const sky = x.createLinearGradient(0, 0, 0, h * 0.74)
  sky.addColorStop(0, tone('--scene-top', '#8fc6e4'))
  sky.addColorStop(1, tone('--scene-low', '#e8f4f6'))
  x.fillStyle = sky
  x.fillRect(0, 0, w, h)
  for (const { name, d, alpha } of LAYERS) {
    const color = tone('--' + name, '#7fae9f')
    x.save()
    x.globalAlpha = alpha
    x.translate(0, h * 0.42)
    x.scale(w / 1440, (h * 0.36) / 320)
    x.fillStyle = color
    x.fill(new Path2D(d))
    x.restore()
  }
  const near = tone('--mtn-near', '#6a9a78')
  const top = tone('--scene-ground', '#a9c99a')
  const ground = x.createLinearGradient(0, h * 0.77, 0, h)
  ground.addColorStop(0, top)
  ground.addColorStop(1, near)
  x.fillStyle = ground
  x.fillRect(0, h * 0.77, w, h * 0.23)
}
