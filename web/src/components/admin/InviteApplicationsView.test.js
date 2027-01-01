// The off-campus review page and the notification that leads to it, compiled
// from the real SFCs and driven through the real api.js transport: what is
// asserted here is the request on the wire and the text on the page.
import test, { after, afterEach } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { compileScript, compileTemplate, parse } from '@vue/compiler-sfc'
import { createRenderer, nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import { createServer } from 'vite'
import en from '../../locales/en.json' with { type: 'json' }
import zh from '../../locales/zh-CN.json' with { type: 'json' }

const REF = '0123456789abcdef'
const OTHER = 'fedcba9876543210'
const BASE = '/api/admin/v1/invite-applications'
const copy = en.adminApplications
const root = fileURLToPath(new URL('../../../', import.meta.url))
const sourceOf = (path) => readFileSync(fileURLToPath(new URL(path, import.meta.url)), 'utf8')

const listeners = new Map()
globalThis.document = { cookie: 'skin_lang=en', documentElement: {} }
globalThis.localStorage = { getItem: () => 'en', setItem() {}, removeItem() {} }
globalThis.location = { pathname: '/admin/invite-applications', search: '', origin: 'http://localhost' }
function setURL(url) {
  const [pathname, search] = String(url).split('?')
  Object.assign(globalThis.location, { pathname, search: search ? `?${search}` : '' })
}
globalThis.history = { pushState: (_s, _t, url) => setURL(url), replaceState: (_s, _t, url) => setURL(url) }
globalThis.window = {
  addEventListener: (name, fn) => listeners.set(name, fn),
  removeEventListener: (name, fn) => { if (listeners.get(name) === fn) listeners.delete(name) },
}

const compiled = new Map()
function compile(path, url) {
  const { descriptor } = parse(sourceOf(path), { filename: path })
  const script = compileScript(descriptor, { id: url })
  const template = compileTemplate({
    source: descriptor.template.content, filename: path, id: url,
    compilerOptions: { bindingMetadata: script.bindings, mode: 'module', hoistStatic: false },
  })
  assert.deepEqual(template.errors, [])
  compiled.set(url, `${script.content.replace('export default', 'const component =')}\n${template.code}\ncomponent.render = render\nexport default component\n`)
}
compile('./InviteApplicationsView.vue', '/src/components/admin/review.test-compiled.js')
compile('../../pages/NotificationsPage.vue', '/src/pages/inbox.test-compiled.js')

const stubs = {
  'DialogPanel.vue': 'import { h } from "vue"; export default { props:["open","title","okText"], emits:["ok","cancel","opened"], setup:(p,{emit,slots})=>()=>p.open?h("div",{class:"dialog"},[h("h2",p.title),slots.default?.(),h("button",{class:"dialog-ok",onClick:()=>emit("ok")},p.okText),h("button",{class:"dialog-cancel",onClick:()=>emit("cancel")},"Cancel")]):h("i") }',
  'EmptyState.vue': 'import { h } from "vue"; export default { props:["text"], setup:(p)=>()=>h("div",{class:"empty"},p.text) }',
  'Pager.vue': 'import { h } from "vue"; export default { props:["page","pages","total"], emits:["update:page"], setup:(p,{emit})=>()=>h("div",{class:"pager",pages:p.pages,turn:(n)=>emit("update:page",n)}) }',
}
const vite = await createServer({
  root, configFile: false, appType: 'custom', logLevel: 'error',
  server: { middlewareMode: true, hmr: false, ws: false },
  optimizeDeps: { noDiscovery: true, include: [] },
  plugins: [{
    name: 'invite-applications-test', enforce: 'pre',
    resolveId(source, importer) {
      if (compiled.has(source)) return source
      const stub = Object.keys(stubs).find((name) => source.endsWith('/' + name))
      if (stub) return '\0stub-' + stub
      // Compiled modules live at virtual ids, so their relative imports are
      // resolved here — to the same file ids the test imports below.
      if (compiled.has(importer) && source.startsWith('.')) return join(root, dirname(importer), source)
    },
    load(id) {
      if (compiled.has(id)) return compiled.get(id)
      if (id.startsWith('\0stub-')) return stubs[id.slice(6)]
    },
  }],
})
after(() => vite.close())
const { default: ReviewView } = await vite.ssrLoadModule('/src/components/admin/review.test-compiled.js')
const { default: InboxPage } = await vite.ssrLoadModule('/src/pages/inbox.test-compiled.js')
const { setUnauthorizedHandler } = await vite.ssrLoadModule('/src/session.js')
const links = await vite.ssrLoadModule('/src/inviteApplication.js')

function hostNode(type, text = '') {
  return { type, text, props: {}, children: [], parent: null, addEventListener() {}, removeEventListener() {} }
}
const renderer = createRenderer({
  createElement: (type) => hostNode(type),
  createText: (text) => hostNode('#text', text),
  createComment: () => hostNode('#comment'),
  setText: (node, text) => { node.text = text },
  setElementText: (node, text) => { node.text = text; node.children = [] },
  parentNode: (node) => node.parent,
  nextSibling: (node) => node.parent?.children[node.parent.children.indexOf(node) + 1] || null,
  insert: (child, parent, anchor = null) => {
    if (child.parent) child.parent.children.splice(child.parent.children.indexOf(child), 1)
    const index = anchor ? parent.children.indexOf(anchor) : parent.children.length
    parent.children.splice(index < 0 ? parent.children.length : index, 0, child)
    child.parent = parent
  },
  remove: (child) => {
    if (!child.parent) return
    child.parent.children.splice(child.parent.children.indexOf(child), 1)
    child.parent = null
  },
  patchProp: (node, key, _previous, value) => { node.props[key] = value },
})
const descendants = (node) => [node, ...node.children.flatMap(descendants)]
const find = (node, predicate) => descendants(node).find(predicate)
const text = (node) => node.text + node.children.map(text).join('')
const byClass = (node, name) => find(node, (n) => String(n.props.class || '').split(' ').includes(name))
const button = (node, label) => find(node, (n) => n.type === 'button' && text(n) === label)
const detailOf = (container) => byClass(container, 'app-detail')
async function settle() {
  for (let i = 0; i < 4; i++) {
    await new Promise((resolve) => setImmediate(resolve))
    await nextTick()
  }
}

const now = Math.floor(Date.now() / 1000)
const application = (over = {}) => ({
  ref: REF, displayName: 'Guest', email: '***@example.test', reason: 'First line\nSecond line', status: 'pending',
  publicReason: '', createdAt: now - 3600, reviewedAt: 0, reviewedBy: 0, expiresAt: now + 6 * 86400, used: false, ...over,
})
const reply = (status, body) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
const conflictReply = () => reply(409, { error: 'common.conflict', code: 'common.conflict', message: 'conflict' })

let app
async function mount(component, handler, search = '') {
  const calls = []
  const errors = []
  setURL('/admin/invite-applications' + search)
  globalThis.fetch = async (path, opts) => {
    const call = { path, method: opts.method, headers: opts.headers, body: opts.body }
    calls.push(call)
    return handler(call, calls)
  }
  app = renderer.createApp(component)
  app.config.errorHandler = (error) => errors.push(error)
  app.use(createI18n({ legacy: false, locale: 'en', messages: { en }, warnHtmlMessage: false }))
  const container = hostNode('root')
  app.mount(container)
  await settle()
  assert.deepEqual(errors, [])
  return { container, calls, state: app._instance.setupState }
}
afterEach(() => { app?.unmount(); app = null })

// A server holding one application; `decide` answers the POST.
function server(current, decide) {
  return ({ path, method }) => {
    if (method === 'POST') return decide()
    if (path.startsWith(BASE + '?')) return reply(200, { items: [current()], total: 41, page: 1, perPage: 20 })
    return reply(200, current())
  }
}
const posts = (calls) => calls.filter((c) => c.method === 'POST')
const detailReads = (calls) => calls.filter((c) => c.path === `${BASE}/${REF}`)

test('a notification links to the review page only for a well-formed ref', async () => {
  const hostile = ['', REF.toUpperCase(), REF + '0', REF.slice(1), REF + '\n', `${REF}&x=1`, '../../../logout', 'javascript:alert(1)', null]
  for (const ref of hostile) {
    assert.equal(links.applicationLink({ kind: 'invite.application', ref }), '', JSON.stringify(ref))
    assert.equal(links.applicationURL(ref), '/admin/invite-applications')
  }
  assert.equal(links.applicationLink({ kind: 'texture.hidden', ref: REF }), '')

  const rows = [REF, ...hostile].map((ref, id) => ({ id, kind: 'invite.application', tid: 0, ref, read: false, createdAt: '2026-12-26T00:00:00Z' }))
  rows.push({ id: 90, kind: 'texture.hidden', tid: 7, ref: 'Cape', read: true, createdAt: '2026-12-26T00:00:00Z' })
  const { container } = await mount(InboxPage, () => reply(200, { notifications: rows, total: rows.length }))
  const hrefs = descendants(container).filter((n) => n.type === 'a').map((n) => n.props.href)
  assert.deepEqual(hrefs, [`/admin/invite-applications?ref=${REF}`, '/skinlib/7'])
  assert.ok(text(container).includes(`Off-campus application ${REF} is waiting for review`))
  assert.equal(text(byClass(container, 'review-note')), en.notifications.reviewNote)
  for (const dict of [en, zh]) assert.ok(dict.notifications.kinds.invite.application.includes('{name}'))
  assert.match(zh.notifications.reviewNote, /不代表已审核/)
})

test('the inbox shows the review note only when an application is on the page', async () => {
  const { container } = await mount(InboxPage, () => reply(200, {
    notifications: [{ id: 1, kind: 'account.unbanned', tid: 0, ref: '', read: false, createdAt: '2026-12-26T00:00:00Z' }], total: 1,
  }))
  assert.equal(byClass(container, 'review-note'), undefined)
})

test('a deep link opens that application, and an invalid ref never reaches the API', async () => {
  const good = await mount(ReviewView, server(() => application()), `?ref=${REF}`)
  assert.equal(detailReads(good.calls).length, 1)
  assert.ok(text(detailOf(good.container)).includes('***@example.test'))
  app.unmount()

  for (const bad of ['../users', REF.toUpperCase(), `${REF}%0A`, '']) {
    const { container, calls } = await mount(ReviewView, server(() => application()), `?ref=${bad}`)
    assert.ok(calls.every((c) => c.path.startsWith(BASE + '?')), `no detail request for ${bad}`)
    assert.ok(text(container).includes(copy.badLink))
    app.unmount()
  }
  app = null
})

test('opening, closing and browser history keep the URL and the detail in step', async () => {
  const { container, calls } = await mount(ReviewView, server(() => application()))
  assert.equal(detailReads(calls).length, 0)
  byClass(container, 'app-row').props.onClick()
  await settle()
  assert.equal(location.search, `?ref=${REF}`)
  assert.ok(button(detailOf(container), copy.approve))
  button(container, copy.back).props.onClick()
  await settle()
  assert.equal(location.search, '')
  assert.ok(text(detailOf(container)).includes(copy.pick))
  setURL(`/admin/invite-applications?ref=${REF}`)
  listeners.get('popstate')()
  await settle()
  assert.ok(button(detailOf(container), copy.approve))
})

test('filters and paging map to the list query', async () => {
  const { container, calls } = await mount(ReviewView, server(() => application()))
  assert.equal(calls[0].path, `${BASE}?status=pending&page=1&perPage=20`)
  byClass(container, 'pager').props.turn(3)
  await settle()
  assert.equal(calls.at(-1).path, `${BASE}?status=pending&page=3&perPage=20`)
  for (const [label, query] of [['Approved', 'status=approved&'], ['Rejected', 'status=rejected&'], ['Expired', 'status=expired&'], ['All', '']]) {
    button(container, label).props.onClick()
    await settle()
    assert.equal(calls.at(-1).path, `${BASE}?${query}page=1&perPage=20`)
  }
})

test('a late list answer cannot replace the current filter', async () => {
  let release
  const { container } = await mount(ReviewView, ({ path }) => {
    if (path.includes('status=approved')) return new Promise((resolve) => { release = resolve })
    return reply(200, { items: [application({ displayName: path.includes('rejected') ? 'Rejected one' : 'Pending one' })], total: 1 })
  })
  button(container, 'Approved').props.onClick()
  await settle()
  button(container, 'Rejected').props.onClick()
  await settle()
  release(reply(200, { items: [application({ displayName: 'Stale' })], total: 1 }))
  await settle()
  assert.ok(text(container).includes('Rejected one'))
  assert.ok(!text(container).includes('Stale'))
})

test('approval asks first, then sends exactly {"decision":"approved"} on the session', async () => {
  let current = application()
  const { container, calls } = await mount(ReviewView, server(() => current, () => {
    current = application({ status: 'approved', reviewedAt: now, reviewedBy: 1, expiresAt: now + 172800 })
    return reply(200, current)
  }), `?ref=${REF}`)
  button(detailOf(container), copy.approve).props.onClick()
  await settle()
  assert.equal(posts(calls).length, 0, 'nothing is sent before the confirmation')
  byClass(container, 'dialog-ok').props.onClick()
  await settle()
  const [post] = posts(calls)
  assert.equal(posts(calls).length, 1)
  assert.equal(post.path, `${BASE}/${REF}/decision`)
  assert.equal(post.body, '{"decision":"approved"}')
  assert.deepEqual(post.headers, { 'Content-Type': 'application/json' }, 'no machine token, no extra header')
  assert.ok(text(detailOf(container)).includes(copy.approvedDone))
  assert.equal(button(detailOf(container), copy.approve), undefined, 'a decided application offers no action')
})

test('rejection needs 1–300 characters and sends the trimmed public reason', async () => {
  const { container, calls, state } = await mount(ReviewView, server(() => application(), () => reply(200, application({
    status: 'rejected', publicReason: 'Please add detail', reviewedAt: now, reviewedBy: 1,
  }))), `?ref=${REF}`)
  button(detailOf(container), copy.reject).props.onClick()
  await settle()
  for (const bad of ['', '  \n ', '字'.repeat(301)]) {
    state.reason = bad
    byClass(container, 'dialog-ok').props.onClick()
    await settle()
    assert.equal(posts(calls).length, 0)
    assert.ok(text(byClass(container, 'dialog')).includes('Enter a reason of 1–300 characters'))
  }
  state.reason = '𠮷'.repeat(300)
  assert.equal(state.reasonLength, 300, 'length counts characters, as the server does')
  state.reason = '  Please add detail\n'
  byClass(container, 'dialog-ok').props.onClick()
  await settle()
  assert.deepEqual(posts(calls).map((c) => c.body), ['{"decision":"rejected","publicReason":"Please add detail"}'])
  assert.ok(text(detailOf(container)).includes('Please add detail'))
})

test('cancelling either dialog sends nothing and leaves the application pending', async () => {
  const { container, calls } = await mount(ReviewView, server(() => application(), () => reply(500, {})), `?ref=${REF}`)
  for (const label of [copy.approve, copy.reject]) {
    button(detailOf(container), label).props.onClick()
    await settle()
    const dialog = byClass(container, 'dialog')
    if (label === copy.reject) assert.ok(text(dialog).includes(copy.rejectHint), 'says who reads the reason')
    byClass(dialog, 'dialog-cancel').props.onClick()
    await settle()
    assert.equal(byClass(container, 'dialog'), undefined)
    assert.ok(button(detailOf(container), copy.approve))
  }
  assert.equal(posts(calls).length, 0)
  for (const dict of [en, zh]) assert.match(dict.adminApplications.rejectHint, /audit log|审计日志/)
})

test('409 re-reads the winning decision and never re-sends', async () => {
  let current = application()
  const { container, calls } = await mount(ReviewView, server(() => current, () => {
    current = application({ status: 'rejected', publicReason: 'Decided elsewhere', reviewedAt: now, reviewedBy: 2 })
    return conflictReply()
  }), `?ref=${REF}`)
  const listsBefore = calls.filter((c) => c.path.startsWith(BASE + '?')).length
  button(detailOf(container), copy.approve).props.onClick()
  await settle()
  byClass(container, 'dialog-ok').props.onClick()
  await settle()
  assert.equal(posts(calls).length, 1)
  assert.equal(detailReads(calls).length, 2)
  assert.equal(calls.filter((c) => c.path.startsWith(BASE + '?')).length, listsBefore + 1)
  const shown = text(detailOf(container))
  assert.ok(shown.includes(copy.conflict))
  assert.ok(shown.includes('Decided elsewhere'))
  assert.equal(button(detailOf(container), copy.approve), undefined)
})

test('when the read after a 409 fails, no action is offered on the stale copy', async () => {
  let decided = false
  const { container } = await mount(ReviewView, ({ path, method }) => {
    if (method === 'POST') { decided = true; return conflictReply() }
    if (path.startsWith(BASE + '?')) return reply(200, { items: [application()], total: 1 })
    return decided ? reply(503, { code: 'common.unavailable' }) : reply(200, application())
  }, `?ref=${REF}`)
  button(detailOf(container), copy.approve).props.onClick()
  await settle()
  byClass(container, 'dialog-ok').props.onClick()
  await settle()
  assert.equal(button(detailOf(container), copy.approve), undefined)
  assert.ok(button(detailOf(container), en.common.retry))
})

test('an unanswered decision is re-read, a refused one keeps the application open', async () => {
  for (const [status, reads] of [[503, 2], [429, 1]]) {
    const { container, calls } = await mount(ReviewView, server(() => application(), () => reply(status, { message: 'nope' })), `?ref=${REF}`)
    button(detailOf(container), copy.approve).props.onClick()
    await settle()
    byClass(container, 'dialog-ok').props.onClick()
    await settle()
    assert.equal(posts(calls).length, 1)
    assert.equal(detailReads(calls).length, reads)
    assert.ok(text(detailOf(container)).includes('nope'))
    app.unmount()
  }
  app = null
})

test('a session that ended is handed to the shell', async () => {
  let notified = 0
  const restore = setUnauthorizedHandler(() => { notified++ })
  try {
    await mount(ReviewView, () => reply(401, { code: 'common.unauthorized' }))
    assert.equal(notified, 1)
  } finally { restore() }
})

test('applicant text stays text, line breaks included', async () => {
  const hostile = '<img src=x onerror=alert(1)>\n\n{{ 7*7 }}\n<script>alert(2)</script>'
  const row = application({ displayName: '<b>Bold</b>', reason: hostile, status: 'rejected', publicReason: '<i>why</i>', reviewedAt: now, reviewedBy: 1 })
  const { container } = await mount(ReviewView, server(() => row), `?ref=${REF}`)
  const blocks = descendants(detailOf(container)).filter((n) => n.props.class === 'app-text')
  assert.deepEqual(blocks.map(text), [hostile, '<i>why</i>'])
  assert.equal(text(find(detailOf(container), (n) => n.type === 'h3')), '<b>Bold</b>')
  assert.equal(find(container, (n) => ['img', 'script', 'b', 'i'].includes(n.type) && n.parent?.props.class === 'app-text'), undefined)
  assert.ok(descendants(container).every((n) => !('innerHTML' in n.props)))
  const source = sourceOf('./InviteApplicationsView.vue')
  assert.doesNotMatch(source, /v-html|innerHTML/)
  assert.match(source, /\.app-text \{[^}]*white-space: pre-wrap/)
})

test('approved and redeemed reads as redeemed; expiry outranks it', async () => {
  const cases = [
    [{ status: 'approved', used: true }, copy.statusUsed, copy.outcomeUsed],
    [{ status: 'approved', used: false }, copy.statusApproved, copy.outcomeApproved],
    [{ status: 'expired', used: true, displayName: '', email: '', reason: '' }, copy.statusExpired, copy.outcomeExpired],
  ]
  for (const [over, badge, outcome] of cases) {
    const { container } = await mount(ReviewView, server(() => application({ reviewedAt: now, reviewedBy: 1, ...over })), `?ref=${REF}`)
    assert.equal(text(byClass(detailOf(container), 'badge')), badge)
    assert.ok(text(detailOf(container)).includes(outcome))
    app.unmount()
  }
  app = null
})

test('a different ref in history replaces the detail and drops the late one', async () => {
  let release
  const { container } = await mount(ReviewView, ({ path }) => {
    if (path.startsWith(BASE + '?')) return reply(200, { items: [], total: 0 })
    if (path.endsWith(REF)) return new Promise((resolve) => { release = resolve })
    return reply(200, application({ ref: OTHER, displayName: 'Beta applicant' }))
  }, `?ref=${REF}`)
  setURL(`/admin/invite-applications?ref=${OTHER}`)
  listeners.get('popstate')()
  await settle()
  release(reply(200, application({ displayName: 'Alpha applicant' })))
  await settle()
  assert.ok(text(detailOf(container)).includes('Beta applicant'))
  assert.ok(!text(detailOf(container)).includes('Alpha applicant'))
})
