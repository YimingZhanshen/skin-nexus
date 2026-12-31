import test from 'node:test'
import assert from 'node:assert/strict'
import { ref } from 'vue'
import { useGroupPhoto } from './useGroupPhoto.js'
import { DEFAULT_SPOTS, RATIOS, exportPNG, cutOf, frameOf, groupBox, loadPicture, pictureOf, seatIn, spotsOf } from '../photo/stage.js'

const names = (g) => g.row.value.map((s) => (s ? s.name : ''))

test('nobody is there until someone is picked, and a new skin keeps pose and turn', () => {
  const g = useGroupPhoto()
  assert.deepEqual(names(g), ['', '', ''])
  assert.equal(g.free.value, 0)
  g.put(1, { name: 'A', skin: '/a' })
  assert.equal(g.people.value, 1)
  assert.equal(g.free.value, 0)
  g.move(1, { pose: 'wave', turn: 'back' })
  g.put(1, { name: 'B', skin: '/b' })
  assert.deepEqual(g.row.value[1], { name: 'B', skin: '/b', pose: 'wave', turn: 'back' })
  g.put(9, { name: 'X' })
  g.move(0, { pose: 'wave' })
  assert.deepEqual(names(g), ['', 'B', ''])
})

test('removing and clearing can be taken back, exactly as it was', () => {
  const g = useGroupPhoto()
  g.put(0, { name: 'A' })
  g.put(2, { name: 'C' })
  g.move(2, { pose: 'cheer' })
  g.remove(2)
  assert.equal(g.undo.value.name, 'C')
  g.takeBack()
  assert.equal(g.row.value[2].pose, 'cheer')
  assert.equal(g.undo.value, null)
  g.clear()
  assert.equal(g.people.value, 0)
  assert.equal(g.undo.value.name, '')
  g.takeBack()
  assert.deepEqual(names(g), ['A', '', 'C'])
})

test('an undo never overwrites someone who came later', () => {
  const g = useGroupPhoto()
  g.put(0, { name: 'A' })
  g.remove(0)
  g.put(0, { name: 'B' })
  assert.equal(g.undo.value, null)
  g.takeBack()
  assert.deepEqual(names(g), ['B', '', ''])
  g.remove(1) // 空位
  g.clear()
  g.clear() // 已经空了，不能把撤回冲成一排空位
  g.takeBack()
  assert.deepEqual(names(g), ['B', '', ''])
})

test('there are as many places as the scene has spots', () => {
  const room = ref(1)
  const g = useGroupPhoto(room)
  assert.deepEqual(names(g), [''])
  g.put(1, { name: 'X' }) // 画面上没有这个位置
  assert.equal(g.people.value, 0)
  assert.equal(g.free.value, 0)
  g.put(0, { name: 'A' })
  assert.equal(g.row.value[0].turn, 'front')
  assert.equal(g.people.value, 1)
  assert.equal(g.free.value, -1)
})

test('a smaller scene seats who it can and keeps the rest for later', () => {
  const room = ref(3)
  const g = useGroupPhoto(room)
  g.put(2, { name: 'C' })
  room.value = 1
  assert.deepEqual(names(g), ['C'], 'the only person picked must be in the picture')
  assert.equal(g.people.value, 1)
  room.value = 3
  g.put(1, { name: 'B' })
  room.value = 1
  assert.deepEqual(names(g), ['C'])
  assert.deepEqual(g.waiting.value.map((s) => s.name), ['B'])
  assert.equal(g.people.value, 1, 'someone out of the picture is not counted')
  g.clear()
  assert.equal(g.waiting.value.length, 0)
  g.takeBack()
  room.value = 2
  assert.deepEqual(names(g), ['C', 'B'])
  // 在大场景里移走，换到小场景再撤回，人也要落在看得见的位置上
  room.value = 3
  g.remove(1)
  g.remove(0)
  g.put(2, { name: 'D' })
  g.remove(2)
  room.value = 1
  g.takeBack()
  assert.deepEqual(names(g), ['D'])
})

test('every spot stays inside the frame for both shapes and any zoom', () => {
  const field = [{ x: 0.32, y: 0.8, h: 0.27 }, { x: 0.43, y: 0.83, h: 0.27 }, { x: 0.67, y: 0.84, h: 0.28 }]
  for (const [W, H] of [[1985, 1494], [1920, 1027], [1600, 1200]]) {
    for (const ratio of Object.values(RATIOS)) for (const zoom of [0, 0.3, 0.75, 1]) for (const spots of [field, DEFAULT_SPOTS]) {
      const f = frameOf(W, H, ratio, spots, zoom)
      assert.ok(f.x >= -1e-6 && f.y >= -1e-6 && f.x + f.w <= W + 1e-6 && f.y + f.h <= H + 1e-6, 'the frame leaves the picture')
      assert.ok(Math.abs(f.w / f.h - ratio) < 1e-9)
      for (const s of spots) {
        const p = seatIn(f, W, H, s)
        assert.ok(p.x > 0 && p.x < 1, `${W}×${H} ${ratio} ${zoom}: x=${p.x}`)
      }
    }
  }
})

test('the whole group fits, heads and arms too, however far apart they stand', () => {
  const wide = [{ x: 0.1, y: 0.9, h: 0.4 }, { x: 0.9, y: 0.9, h: 0.4 }]
  const cases = { wide, edges: [{ x: 0, y: 1, h: 0.3 }, { x: 1, y: 1, h: 0.3 }], giant: [{ x: 0.5, y: 1, h: 1 }], high: [{ x: 0.02, y: 0.3, h: 0.6 }], DEFAULT_SPOTS }
  for (const [W, H] of [[1600, 900], [900, 1600], [1000, 1000], [4000, 500]]) {
    for (const [shape, ratio] of Object.entries(RATIOS)) for (const zoom of [0, 0.3, 1]) for (const [name, spots] of Object.entries(cases)) {
      const at = `${name} ${W}×${H} ${shape} zoom ${zoom}`
      const f = frameOf(W, H, ratio, spots, zoom), box = groupBox(W, H, spots)
      assert.ok(Math.abs(f.w / f.h - ratio) < 1e-9, at)
      assert.ok(box.left >= f.x - 1e-6 && box.right <= f.x + f.w + 1e-6, `${at}: cut at the side`)
      assert.ok(box.top >= f.y - 1e-6 && box.bottom <= f.y + f.h + 1e-6, `${at}: cut at the head or feet`)
      for (const s of spots) {
        const p = seatIn(f, W, H, s)
        assert.ok(p.x > 0 && p.x < 1 && p.y <= 1 && p.y - p.h >= 0, `${at}: ${JSON.stringify(p)}`)
      }
      // 图片那一块按原比例落在成品里，不拉伸、不越界
      const w = 1600, h = Math.round(w / ratio), c = cutOf(W, H, f, w, h)
      assert.ok(c.sx >= 0 && c.sy >= 0 && c.sx + c.sw <= W + 1e-6 && c.sy + c.sh <= H + 1e-6, at)
      assert.ok(c.dx >= -1e-6 && c.dy >= -1e-6 && c.dx + c.dw <= w + 1e-6 && c.dy + c.dh <= h + 1e-6, at)
      assert.ok(Math.abs(c.dw / c.sw - c.dh / c.sh) < 2e-3, at)
      assert.equal(c.full, f.x >= -1 && f.y >= -1 && f.x + f.w <= W + 1 && f.y + f.h <= H + 1, at)
    }
  }
  const f = frameOf(1600, 900, 1, wide)
  assert.ok(seatIn(f, 1600, 900, wide[0]).x > 0.05 && seatIn(f, 1600, 900, wide[1]).x < 0.95)
})

test('a scene falls back sky by sky and says which picture it used', () => {
  const scene = { images: { day: '/d', night: '/n' } }
  assert.deepEqual(pictureOf(scene, 'night'), { url: '/n', sky: 'night' })
  assert.deepEqual(pictureOf(scene, 'rain'), { url: '/d', sky: 'day' })
  assert.deepEqual(pictureOf({ images: { any: '/a', day: '/d' } }, ''), { url: '/a', sky: 'any' })
  assert.deepEqual(pictureOf({}, 'day'), { url: '', sky: '' })
  assert.equal(spotsOf({ spots: [] }), DEFAULT_SPOTS)
  assert.equal(spotsOf({ spots: Array(5).fill({ x: 0.5, y: 0.9, h: 0.3 }) }).length, 3)
})

test('a tainted canvas is an answer, not an exception', async () => {
  const boom = (name) => ({ toBlob() { throw Object.assign(new Error('x'), { name }) } })
  assert.deepEqual(await exportPNG(boom('SecurityError')), { reason: 'blocked' })
  assert.deepEqual(await exportPNG(boom('RangeError')), { reason: 'failed' })
  assert.deepEqual(await exportPNG({ toBlob: (cb) => cb(null) }), { reason: 'failed' })
  assert.deepEqual(await exportPNG({ toBlob: (cb) => cb('png') }), { blob: 'png' })
})

test('a picture without CORS is still shown, and marked as not savable', async () => {
  const asked = []
  const host = (allow) => () => {
    const img = {}
    Object.defineProperty(img, 'src', { set(v) {
      asked.push(img.crossOrigin || '')
      queueMicrotask(() => (allow(img.crossOrigin) ? img.onload() : img.onerror()))
    } })
    return img
  }
  assert.equal((await loadPicture('/a', host(() => true))).blocked, false)
  assert.deepEqual(asked.splice(0), ['anonymous'])
  assert.equal((await loadPicture('https://x/a', host((cors) => !cors))).blocked, true)
  assert.deepEqual(asked, ['anonymous', ''])
  assert.equal(await loadPicture('https://x/404', host(() => false)), null)
})
