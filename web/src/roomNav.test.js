import test from 'node:test'
import assert from 'node:assert/strict'
import { badgeText, buildRooms, dockRooms, plainClick, roomHref, roomOf } from './roomNav.js'
import { viewURLs, legacyRoutes } from './routes.js'

const member = { id: 1, permission: 0, unreadNotifications: 3 }
const ids = (rooms) => rooms.map((r) => r.id)

test('rooms keep one order and admin sits last, only for admins', () => {
  const base = ['dashboard', 'closet', 'players', 'upload', 'account', 'messages', 'access']
  assert.deepEqual(ids(buildRooms({ user: member })), base)
  assert.deepEqual(ids(buildRooms({ user: member, isAdmin: true })), [...base, 'admin'])
  assert.deepEqual(buildRooms({ user: null }), [])
})

test('capabilities change sub-tabs, never the room strip', () => {
  const off = buildRooms({ user: member })
  const on = buildRooms({ user: member, oidc: true, union: true, servers: true })
  assert.deepEqual(ids(off), ids(on))
  assert.deepEqual(on.find((r) => r.id === 'access').tabs.map((x) => x.id), ['access', 'union', 'servers'])
  assert.deepEqual(off.find((r) => r.id === 'account').tabs.map((x) => x.id), ['profile'])
})

test('messages appear once and carry the only badge', () => {
  const rooms = buildRooms({ user: member, isAdmin: true })
  assert.equal(rooms.flatMap((r) => r.tabs).filter((x) => x.id === 'notifications').length, 1)
  assert.deepEqual(rooms.filter((r) => r.badge).map((r) => [r.id, r.badge]), [['messages', 3]])
  assert.equal(badgeText(99), '99')
  assert.equal(badgeText(100), '99+')
})

test('every tab belongs to its own room; admin never lights the account room', () => {
  for (const room of buildRooms({ user: member, isAdmin: true, oidc: true, union: true, servers: true })) {
    for (const tab of room.tabs) {
      assert.equal(roomOf(tab.id), room.id, tab.id)
      assert.ok(viewURLs[tab.id], `${tab.id} has no address`)
      assert.equal(legacyRoutes[viewURLs[tab.id]], tab.id, `${tab.id} does not survive a reload`)
    }
  }
  assert.equal(roomOf('admin'), 'admin')
  assert.equal(roomOf('skinlib'), '')
  assert.equal(roomOf('help'), '')
})

test('the phone dock is five fixed slots picked from the same rooms', () => {
  const all = { oidc: true, union: true, servers: true, plugins: [{ path: '/ext/a/x', label: 'X' }] }
  const want = ['dashboard', 'closet', 'upload', 'messages', 'account']
  for (const rooms of [buildRooms({ user: member }), buildRooms({ user: member, isAdmin: true, ...all })]) {
    assert.deepEqual(ids(dockRooms(rooms)), want)
    for (const r of dockRooms(rooms)) assert.ok(rooms.includes(r), 'the dock keeps no copy of a room')
  }
  assert.deepEqual(dockRooms([]), [])
})

test('the dock lights the same room as the title strip, or nothing at all', () => {
  const dock = ids(dockRooms(buildRooms({ user: member, isAdmin: true })))
  const lit = (view, ext) => dock.filter((id) => id === roomOf(view, ext))
  assert.deepEqual(lit('apps'), ['account'])
  assert.deepEqual(lit('myreports'), ['messages'])
  // 停在管理页时以前亮着「账号」
  for (const view of ['admin', 'players', 'access', 'union', 'servers', 'skinlib', 'help']) assert.deepEqual(lit(view), [], view)
  assert.deepEqual(lit('ext', '/ext/a/x'), [])
})

test('dock links are real addresses and leave modified clicks to the browser', () => {
  assert.deepEqual(dockRooms(buildRooms({ user: member })).map(roomHref),
    ['/user/dashboard', '/user/closet', '/user/upload', '/user/notifications', '/user/profile'])
  const click = (over) => plainClick({ button: 0, metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, ...over })
  assert.equal(click({}), true)
  for (const over of [{ button: 1 }, { ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }]) assert.equal(click(over), false)
})

test('plugin pages sit between access and admin and match by path', () => {
  const rooms = buildRooms({ user: member, isAdmin: true, plugins: [{ path: '/ext/a/x', label: 'X' }] })
  assert.deepEqual(ids(rooms).slice(-3), ['access', 'ext:/ext/a/x', 'admin'])
  assert.equal(roomOf('ext', '/ext/a/x'), 'ext:/ext/a/x')
})
