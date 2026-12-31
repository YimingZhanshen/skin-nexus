import test from 'node:test'
import assert from 'node:assert/strict'
import { useGroupPhoto } from './useGroupPhoto.js'
import { DEFAULT_SPOTS, RATIOS, exportPNG, frameOf, loadPicture, pictureOf, seatIn, spotsOf } from '../photo/stage.js'

const names = (g) => g.seats.value.map((s) => (s ? s.name : ''))

test('nobody is there until someone is picked, and a new skin keeps pose and turn', () => {
  const g = useGroupPhoto()
  assert.deepEqual(names(g), ['', '', ''])
  assert.equal(g.free.value, 0)
  g.put(1, { name: 'A', skin: '/a' })
  assert.equal(g.people.value, 1)
  assert.equal(g.free.value, 0)
  g.move(1, { pose: 'wave', turn: 'back' })
  g.put(1, { name: 'B', skin: '/b' })
  assert.deepEqual(g.seats.value[1], { name: 'B', skin: '/b', pose: 'wave', turn: 'back' })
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
  assert.equal(g.seats.value[2].pose, 'cheer')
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

test('every spot stays inside the frame for both shapes and any zoom', () => {
  const field = [{ x: 0.32, y: 0.8, h: 0.27 }, { x: 0.43, y: 0.83, h: 0.27 }, { x: 0.67, y: 0.84, h: 0.28 }]
  for (const [W, H] of [[1985, 1494], [1920, 1027], [900, 1600]]) {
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
