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

// 服务端存着 tid；fail 里列出的那几次保存照样落库，但客户端收到的是超时。
function flaky({ lost = [], refused = [], unreadable = () => false } = {}) {
  let tid = 10, n = 0
  const calls = []
  return { calls, api: {
    players: async () => { if (unreadable(n)) throw new Error('offline'); return { players: [role({ SkinTID: tid })] } },
    setSkin: async (_pid, next) => {
      n++; calls.push(next)
      if (refused.includes(n)) throw new Error('refused')
      tid = next
      if (lost.includes(n)) throw new Error('timeout')
    },
  } }
}
const scarf = { ...slim, id: 30, label: 'Scarf' }

test('a timed-out save that landed is a success, and undo goes back one step, not two', async () => {
  const s = flaky({ lost: [2] })
  const w = useWardrobe({ api: s.api })
  await w.load()
  await w.wear('skin', slim)
  assert.equal(await w.wear('skin', scarf), true)
  assert.equal(wornTid(w.player.value, 'skin'), 30)
  assert.equal(w.failure.value, null, 'it is on: do not claim it was put back')
  assert.equal(w.undo.value.label, 'Scarf')
  assert.equal(await w.takeBack(), true)
  assert.deepEqual(s.calls, [20, 30, 20])
  assert.equal(wornTid(w.player.value, 'skin'), 20)
})

test('a timed-out take-back that landed leaves nothing to take back', async () => {
  const s = flaky({ lost: [2] })
  const w = useWardrobe({ api: s.api })
  await w.load()
  await w.wear('skin', slim)
  assert.equal(await w.takeBack(), true)
  assert.equal(wornTid(w.player.value, 'skin'), 10)
  assert.equal(w.undo.value, null)
  assert.equal(w.failure.value, null)
})

test('a refused save keeps the earlier undo; an unconfirmed one drops it', async () => {
  const no = flaky({ refused: [2] })
  const a = useWardrobe({ api: no.api })
  await a.load()
  await a.wear('skin', slim)
  assert.equal(await a.wear('skin', scarf), false)
  assert.equal(a.failure.value.reason, 'refused')
  assert.equal(await a.takeBack(), true)
  assert.deepEqual(no.calls, [20, 30, 10])

  const dark = flaky({ lost: [2], unreadable: (n) => n === 2 })
  const b = useWardrobe({ api: dark.api })
  await b.load()
  await b.wear('skin', slim)
  assert.equal(await b.wear('skin', scarf), false)
  assert.equal(b.failure.value.reason, 'timeout')
  assert.equal(b.undo.value, null, 'nobody knows what is on, so there is no known step back')

  // The next save lands, but what it replaced was never confirmed (30, not the 20 on screen).
  assert.equal(await b.wear('skin', { ...slim, id: 40, label: 'Boots' }), true)
  assert.equal(b.undo.value, null, 'the outfit it replaced was a guess')
  assert.equal(await b.takeBack(), false)
  assert.deepEqual(dark.calls, [20, 30, 40])
  // That save is itself a confirmed baseline, so undo works again from here.
  await b.wear('skin', { ...slim, id: 50, label: 'Hat' })
  assert.equal(await b.takeBack(), true)
  assert.deepEqual(dark.calls, [20, 30, 40, 50, 40])
})

test('while the slot is unconfirmed, picking the outfit on screen still saves it', async () => {
  const s = flaky({ lost: [2], unreadable: (n) => n === 2 })
  const w = useWardrobe({ api: s.api })
  await w.load()
  await w.wear('skin', slim)
  await w.wear('skin', scarf)
  assert.equal(wornTid(w.player.value, 'skin'), 20, 'on screen; the server has 30')
  assert.equal(await w.wear('skin', slim), true)
  assert.deepEqual(s.calls, [20, 30, 20])
  assert.equal(w.undo.value, null)
})

test('a later successful read is a baseline too', async () => {
  let offline = false
  const s = flaky({ lost: [2], unreadable: () => offline })
  const w = useWardrobe({ api: s.api })
  await w.load()
  await w.wear('skin', slim)
  offline = true
  await w.wear('skin', scarf)
  offline = false
  await w.load()
  await w.wear('skin', { ...slim, id: 40 })
  assert.equal(await w.takeBack(), true)
  assert.deepEqual(s.calls, [20, 30, 40, 30])
})

test('no new save starts until a failed one has been checked against the server', async () => {
  const recheck = deferred()
  let reads = 0
  const calls = []
  const w = useWardrobe({ api: {
    players: () => (reads++ ? recheck.promise : Promise.resolve({ players: [role()] })),
    setSkin: async (_pid, tid) => { calls.push(tid); throw new Error('timeout') },
  } })
  await w.load()
  const first = w.wear('skin', slim)
  await tick()
  assert.equal(await w.wear('skin', scarf), false)
  assert.deepEqual(calls, [20])
  recheck.resolve({ players: [role({ SkinTID: 20 })] })
  assert.equal(await first, true)
  assert.equal(w.saving.value, 0)
})

test('an outfit changed elsewhere drops an undo that no longer matches', async () => {
  let tid = 10
  const w = useWardrobe({ api: { players: async () => ({ players: [role({ SkinTID: tid })] }), setSkin: async (_pid, next) => { tid = next } } })
  await w.load()
  await w.wear('skin', slim)
  await w.load()
  assert.ok(w.undo.value)
  tid = 40
  await w.load()
  assert.equal(w.undo.value, null)
})

test('picking another role while a save is in flight is what gets remembered', async () => {
  const save = deferred()
  const kept = []
  const w = useWardrobe({
    api: { players: async () => ({ players: [role(), role({ ID: 2, Name: 'Role_Two' })] }), setSkin: () => save.promise },
    remember: (id) => { kept.push(id) },
  })
  await w.load()
  const wearing = w.wear('skin', slim)
  w.choose(2)
  save.resolve()
  assert.equal(await wearing, true)
  assert.equal(w.playerId.value, 2)
  assert.equal(kept.at(-1), 2)
})
