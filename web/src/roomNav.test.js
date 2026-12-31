import test from 'node:test'
import assert from 'node:assert/strict'
import { badgeText, buildRooms, roomOf } from './roomNav.js'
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

test('plugin pages sit between access and admin and match by path', () => {
  const rooms = buildRooms({ user: member, isAdmin: true, plugins: [{ path: '/ext/a/x', label: 'X' }] })
  assert.deepEqual(ids(rooms).slice(-3), ['access', 'ext:/ext/a/x', 'admin'])
  assert.equal(roomOf('ext', '/ext/a/x'), 'ext:/ext/a/x')
})
