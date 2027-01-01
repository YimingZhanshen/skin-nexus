// roomNav.js — 「我的后台」的八间屋子，以及每个视图属于哪一间。
//
// 纯数据，不碰 DOM：标签怎么排、哪一项亮、角标给谁，都能在 node 里测。以前「管理」
// 不在侧栏的映射里，窄屏停在管理页时亮着的是上一项；现在每个视图都有归属，查不到
// 归属就谁也不亮，不会亮错。
//
// 一间屋子装多个视图时（账号＝资料＋授权），第一项是进门默认看到的，其余在子标签里。

import { viewURLs } from './routes.js'

export function buildRooms({ user, isAdmin = false, oidc = false, union = false, servers = false, plugins = [] } = {}) {
  if (!user) return []
  const rooms = [
    { id: 'dashboard', labelKey: 'nav.dashboard', tabs: [{ id: 'dashboard', labelKey: 'nav.dashboard' }] },
    { id: 'closet', labelKey: 'nav.closet', tabs: [{ id: 'closet', labelKey: 'nav.closet' }] },
    { id: 'players', labelKey: 'nav.players', tabs: [{ id: 'players', labelKey: 'nav.players' }] },
    { id: 'upload', labelKey: 'nav.upload', tabs: [{ id: 'upload', labelKey: 'nav.upload' }] },
    {
      id: 'account', labelKey: 'nav.account', sep: true,
      tabs: [
        { id: 'profile', labelKey: 'nav.profile' },
        // 授权页读的是 /api/v1/oidc/*，提供方没挂载时没有这一页。
        ...(oidc ? [{ id: 'apps', labelKey: 'nav.apps' }] : []),
      ],
    },
    {
      id: 'messages', labelKey: 'nav.messages', badge: Number(user.unreadNotifications || 0),
      tabs: [
        { id: 'notifications', labelKey: 'nav.notifications' },
        { id: 'myreports', labelKey: 'nav.myReports' },
      ],
    },
    {
      id: 'access', labelKey: 'nav.access',
      tabs: [
        { id: 'access', labelKey: 'nav.accessHome' },
        ...(union ? [{ id: 'union', labelKey: 'nav.union' }] : []),
        ...(servers ? [{ id: 'servers', labelKey: 'nav.servers' }] : []),
      ],
    },
  ]
  plugins.forEach((p, i) => rooms.push({ id: 'ext:' + p.path, label: p.label, path: p.path, sep: i === 0, tabs: [] }))
  if (isAdmin) rooms.push({ id: 'admin', labelKey: 'nav.admin', sep: true, tabs: [{ id: 'admin', labelKey: 'nav.admin' }] })
  return rooms
}

// 归属表不看能力开关：联盟刚被关掉、页面还没切走的那一刻，「接入」仍然是对的答案。
const OWNER = {
  dashboard: 'dashboard', closet: 'closet', players: 'players', upload: 'upload',
  profile: 'account', apps: 'account',
  notifications: 'messages', myreports: 'messages',
  access: 'access', union: 'access', servers: 'access',
  admin: 'admin',
}
export function roomOf(view, extPath = '') {
  if (view === 'ext') return 'ext:' + extPath
  return OWNER[view] || ''
}

// 手机底栏：五格，拇指最常去的几间。完整的八间仍在页面标题那一排，两边用同一份
// 屋子和同一个 roomOf，所以亮的永远是同一间；停在底栏没有的屋子（角色、接入、管理、
// 插件页）时底栏谁也不亮。
const DOCK = ['dashboard', 'closet', 'upload', 'messages', 'account']
export function dockRooms(rooms) {
  return DOCK.map((id) => rooms.find((r) => r.id === id)).filter(Boolean)
}

export const roomHref = (r) => r.path || viewURLs[r.tabs[0].id]

// 地址是真的，中键和 Ctrl 点击照常开新标签；只有普通左键走站内切换。
export function plainClick(e) {
  return e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey
}

export function badgeText(n) {
  return n > 99 ? '99+' : String(n)
}
