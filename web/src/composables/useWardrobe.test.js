import test from 'node:test'
import assert from 'node:assert/strict'
import { useWardrobe, wornTid } from './useWardrobe.js'

const role = (over = {}) => ({
  ID: 1, Name: 'Role_One', SkinTID: 10, SkinURL: '/textures/a', SkinHash: 'a', SkinPreviewURL: '/preview/10', SkinModel: 'default',
  CapeTID: 5, CapeURL: '/textures/c', CapeHash: 'c', ...over,
})
const slim = { id: 20, url: '/textures/b', hash: 'b', previewURL: '/preview/20', model: 'slim', label: 'Coat' }
function deferred() {
  let resolve, reject
  const promise = new Promise((a, b) => { resolve = a; reject = b })
  return { promise, resolve, reject }
}
const tick = () => new Promise((r) => setImmediate(r))

test('wearing shows at once, saves the right slot, and can be taken back', async () => {
  const calls = []
  const w = useWardrobe({ api: { players: async () => ({ players: [role()] }), setSkin: async (...a) => { calls.push(a) } } })
  await w.load()
  const done = w.wear('skin', slim)
  assert.equal(w.player.value.SkinTID, 20)
  assert.equal(w.player.value.SkinModel, 'slim')
  assert.equal(w.player.value.CapeTID, 5)
  assert.equal(await done, true)
  assert.equal(w.undo.value.label, 'Coat')
  assert.equal(await w.takeBack(), true)
  assert.deepEqual(calls, [[1, 20], [1, 10]])
  assert.deepEqual(w.player.value, role())
  assert.equal(w.undo.value, null)
})

test('a refused save puts the old outfit back and keeps the reason', async () => {
  let reads = 0
  const w = useWardrobe({ api: {
    players: async () => { reads++; return { players: [role()] } },
    setSkin: async () => { throw new Error('not in your closet') },
  } })
  await w.load()
  assert.equal(await w.wear('skin', slim), false)
  assert.deepEqual(w.player.value, role())
  assert.equal(w.failure.value.reason, 'not in your closet')
  assert.equal(w.undo.value, null)
  await tick()
  assert.equal(reads, 2)
  assert.equal(w.failure.value.reason, 'not in your closet', 'the re-read must not wipe the reason')
})

test('a timed-out save that did land ends on what the server says', async () => {
  let saved = false
  const w = useWardrobe({ api: {
    players: async () => ({ players: [saved ? role({ SkinTID: 20 }) : role()] }),
    setSkin: async () => { saved = true; throw new Error('timeout') },
  } })
  await w.load()
  await w.wear('skin', slim)
  await tick()
  assert.equal(wornTid(w.player.value, 'skin'), 20)
})

test('a failed take-back keeps the current outfit and the undo', async () => {
  let n = 0
  const w = useWardrobe({ api: {
    players: async () => ({ players: [n ? role({ SkinTID: 20 }) : role()] }),
    setSkin: async () => { if (n++) throw new Error('gone from closet') },
  } })
  await w.load()
  await w.wear('skin', slim)
  assert.equal(await w.takeBack(), false)
  assert.equal(wornTid(w.player.value, 'skin'), 20)
  assert.ok(w.undo.value)
})

test('one save at a time; a stale role list cannot undo a fresh outfit', async () => {
  const save = deferred()
  const slow = deferred()
  let first = true
  const calls = []
  const w = useWardrobe({ api: {
    players: () => { if (first) { first = false; return Promise.resolve({ players: [role()] }) } return slow.promise },
    setSkin: (...a) => { calls.push(a); return save.promise },
    setCape: async (...a) => { calls.push(a) },
  } })
  await w.load()
  const stale = w.load()
  const wearing = w.wear('skin', slim)
  assert.equal(await w.wear('cape', null), false)
  slow.resolve({ players: [role()] })
  await stale
  assert.equal(w.player.value.SkinTID, 20)
  save.resolve()
  assert.equal(await wearing, true)
  assert.equal(calls.length, 1)
})

test('taking off sends 0 and the last role is remembered only if it is still ours', async () => {
  const calls = []
  let kept = 0
  const w = useWardrobe({
    api: { players: async () => ({ players: [role(), role({ ID: 2, Name: 'Role_Two' })] }), setCape: async (...a) => { calls.push(a) } },
    recall: () => 2, remember: (id) => { kept = id },
  })
  await w.load()
  assert.equal(w.playerId.value, 2)
  await w.wear('cape', null)
  assert.deepEqual(calls, [[2, 0]])
  assert.equal(kept, 2)
  w.choose(99)
  assert.equal(w.playerId.value, 2)
  const other = useWardrobe({ api: { players: async () => ({ players: [role()] }) }, recall: () => 77 })
  await other.load()
  assert.equal(other.playerId.value, 1)
})
