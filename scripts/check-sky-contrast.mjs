#!/usr/bin/env node
// scripts/check-sky-contrast.mjs — every sky keeps body text, links, status
// colours and filled-button labels at WCAG AA (4.5:1) on every surface they sit
// on. The four palettes are hand-picked hex values; a nudge to one of them is
// invisible in review and only shows up as unreadable text at one time of day.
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

const problems = []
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
}
if (problems.length) {
  console.error('sky contrast: FAIL\n- ' + problems.join('\n- '))
  process.exit(1)
}
console.log(`sky contrast: OK — ${checked} pairs over ${SKIES.length} skies, lowest ${lowest.toFixed(2)}:1`)
