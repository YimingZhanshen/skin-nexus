#!/usr/bin/env node
// scripts/check-sky-contrast.mjs — every sky keeps body text, links, status
// colours and filled-button labels at WCAG AA (4.5:1) on every surface they sit
// on. The four palettes are hand-picked hex values; a nudge to one of them is
// invisible in review and only shows up as unreadable text at one time of day.
// The same holds for hero copy and the glass topbar over a theme pack's landing
// picture: the pack is unknown, so both are measured over pure black and white.
import { readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const css = readFileSync(join(root, 'server/cmd/skin-nexus/theme-sky.css'), 'utf8').replace(/\r\n/g, '\n')
const SKIES = ['day', 'dusk', 'rain', 'night']
const AA = 4.5
const SURFACES = ['--bg', '--panel', '--ink-3']
const ON_SURFACE = ['--text', '--moon-2', '--muted', '--jade', '--jade-hi', '--gold', '--ok', '--danger-ink']
const PAIRS = [
  ...ON_SURFACE.flatMap((fg) => SURFACES.map((bg) => [fg, bg])),
  ['--on-cinnabar', '--accent'], ['--on-cinnabar', '--cinnabar-hi'],
  ['--on-danger', '--danger'], ['--on-danger', '--danger-hi'],
  // hero and dressing-room copy sits straight on the painted sky
  ['--text', '--scene-top'], ['--text', '--scene-low'],
]
const lum = (hex) => {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map((c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const ratio = (a, b) => { const [x, y] = [lum(a), lum(b)].sort((m, n) => n - m); return (x + 0.05) / (y + 0.05) }

// Fixed --bg veil over landing_backgrounds pictures (landing.go, landingPhotoCSS).
const landing = readFileSync(join(root, 'server/cmd/skin-nexus/landing.go'), 'utf8')
const veil = (name) => Number(landing.match(new RegExp(`--veil-${name}: color-mix\\(in srgb, var\\(--bg\\) (\\d+)%, transparent\\)`))?.[1]) / 100
const VEIL = { copy: veil('copy'), rest: veil('rest') }
const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16))
const over = (top, a, under) => top.map((c, i) => c * a + under[i] * (1 - a))
const toHex = (c) => '#' + c.map((v) => Math.round(v).toString(16).padStart(2, '0')).join('')

const problems = []
if (!(VEIL.copy > 0 && VEIL.rest > 0)) problems.push('landing.go: the picture veil was not found — the parser went blind')
let checked = 0
let lowest = Infinity
for (const sky of SKIES) {
  const block = css.match(new RegExp(`:root:where\\(\\[data-sky="${sky}"\\]\\) \\{\\n([\\s\\S]*?)\\n\\}`))
  if (!block) { problems.push(`${sky}: block not found — the parser went blind`); continue }
  const tok = Object.fromEntries([...block[1].matchAll(/(--[\w-]+):\s*(#[0-9a-f]{6})\s*;/gi)].map((m) => [m[1], m[2]]))
  for (const [fg, bg] of PAIRS) {
    if (!tok[fg] || !tok[bg]) { problems.push(`${sky}: ${tok[fg] ? bg : fg} must be a 6-digit hex so it can be measured`); continue }
    const r = ratio(tok[fg], tok[bg])
    checked++
    lowest = Math.min(lowest, r)
    if (r < AA) problems.push(`${sky}: ${fg} ${tok[fg]} on ${bg} ${tok[bg]} is ${r.toFixed(2)}:1, needs ${AA}:1`)
  }
  const glass = Object.fromEntries([...block[1].matchAll(/(--glass(?:-solid)?):\s*rgba\((\d+), (\d+), (\d+), ([\d.]+)\)/g)].map((m) => [m[1], m.slice(2).map(Number)]))
  if (!glass['--glass'] || !glass['--glass-solid']) { problems.push(`${sky}: --glass / --glass-solid must be rgba() so they can be measured`); continue }
  for (const [name, pixel] of [['black', [0, 0, 0]], ['white', [255, 255, 255]]]) {
    const copy = over(rgb(tok['--bg']), VEIL.copy, pixel)
    const rest = over(rgb(tok['--bg']), VEIL.rest, pixel)
    const on = (key, under) => over(glass[key].slice(0, 3), glass[key][3], under)
    for (const [fg, where, bg] of [
      ['--text', 'hero copy', copy],
      ['--jade', 'hero link', on('--glass-solid', copy)], ['--moon-2', 'sky picker', on('--glass-solid', copy)],
      ['--text', 'topbar', on('--glass', rest)], ['--moon-2', 'topbar', on('--glass', rest)],
    ]) {
      const r = ratio(tok[fg], toHex(bg))
      checked++
      lowest = Math.min(lowest, r)
      if (r < AA) problems.push(`${sky}: ${where} ${fg} over a ${name} landing picture is ${r.toFixed(2)}:1, needs ${AA}:1`)
    }
  }
}
if (problems.length) {
  console.error('sky contrast: FAIL\n- ' + problems.join('\n- '))
  process.exit(1)
}
console.log(`sky contrast: OK — ${checked} pairs over ${SKIES.length} skies, lowest ${lowest.toFixed(2)}:1`)
