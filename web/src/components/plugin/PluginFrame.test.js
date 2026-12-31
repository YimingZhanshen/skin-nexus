// 换天色时，已经加载好的插件页要跟着换颜色，而且只换颜色：不重新握手，不带任何凭据。
import test, { beforeEach } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { compileScript, compileTemplate, parse } from '@vue/compiler-sfc'
import { createRenderer, ref } from 'vue'
import { createI18n } from 'vue-i18n'
import { createServer } from 'vite'
import en from '../../locales/en.json' with { type: 'json' }

const filename = fileURLToPath(new URL('./PluginFrame.vue', import.meta.url))
const { descriptor } = parse(readFileSync(filename, 'utf8'), { filename })
const script = compileScript(descriptor, { id: 'plugin-frame-test' })
const template = compileTemplate({
  source: descriptor.template.content, filename, id: 'plugin-frame-test',
  compilerOptions: { bindingMetadata: script.bindings, mode: 'module', hoistStatic: false },
})
assert.deepEqual(template.errors, [])
const url = '/src/components/plugin/PluginFrame.test-compiled.js'
const code = `${script.content.replace('export default', 'const component =')}\n${template.code}\ncomponent.render = render\nexport default component\n`
const vite = await createServer({
  root: fileURLToPath(new URL('../../../', import.meta.url)),
  configFile: false,
  server: { middlewareMode: true, hmr: false, ws: false },
  appType: 'custom',
  optimizeDeps: { noDiscovery: true, include: [] },
  plugins: [{
    name: 'plugin-frame-test',
    enforce: 'pre',
    resolveId(source) {
      if (source === url) return source
      if (source.endsWith('/pluginUI.js')) return '\0plugin-ui'
      if (source.endsWith('/dialog.js')) return '\0dialog'
    },
    load(id) {
      if (id === url) return code
      if (id === '\0plugin-ui') return 'export const assetURL = (p, s) => `/plugin-assets/${p}/${s}`'
      if (id === '\0dialog') return 'export const confirmDialog = async () => false'
    },
  }],
})
const { default: PluginFrame } = await vite.ssrLoadModule(url)
await vite.close()

const skies = { day: { '--bg': '#f4f8ff', '--jade': '#1a5fd0' }, night: { '--bg': '#120a1c', '--jade': '#f1c48b' } }
let page
const root = { lang: 'zh-CN', getAttribute: () => page.sky }
globalThis.document = { documentElement: root }
globalThis.getComputedStyle = () => ({ getPropertyValue: (name) => (skies[page.sky] || {})[name] || '' })
globalThis.location = { origin: 'https://skin.example.com', pathname: '/ext/demo/page', search: '' }
globalThis.fetch = async () => new Response(JSON.stringify({ token: 'csrf-secret' }), { status: 200 })

const tick = () => new Promise((resolve) => setTimeout(resolve, 5))

function mount() {
  const listeners = new Map()
  globalThis.window = {
    addEventListener: (type, fn) => listeners.set(type, [...(listeners.get(type) || []), fn]),
    removeEventListener: (type, fn) => listeners.set(type, (listeners.get(type) || []).filter((f) => f !== fn)),
    dispatchEvent() {},
  }
  const sent = []
  // 冻结：真的 window 不会被 ref 包成响应式代理，假的也不能
  const child = Object.freeze({ postMessage: (msg, target) => sent.push({ ...msg, target }) })
  const node = (type) => ({ type, props: {}, children: [], parent: null, ...(type === 'iframe' ? { contentWindow: child } : {}) })
  const renderer = createRenderer({
    createElement: node, createText: () => node('#text'), createComment: () => node('#comment'),
    setText() {}, setElementText() {},
    parentNode: (n) => n.parent,
    nextSibling: (n) => n.parent?.children[n.parent.children.indexOf(n) + 1] || null,
    insert(c, p, anchor = null) {
      const at = anchor ? p.children.indexOf(anchor) : p.children.length
      p.children.splice(at < 0 ? p.children.length : at, 0, c)
      c.parent = p
    },
    remove(c) { if (c.parent) { c.parent.children.splice(c.parent.children.indexOf(c), 1); c.parent = null } },
    patchProp() {},
  })
  const app = renderer.createApp(PluginFrame, { plugin: 'demo', src: 'ui/page.html' })
  app.use(createI18n({ legacy: false, locale: 'en', messages: { en } }))
  app.provide('sessionUser', ref({ id: 7, nickname: 'demo' }))
  app.mount(node('root'))
  const fire = (type, ev) => { for (const fn of listeners.get(type) || []) fn(ev) }
  return {
    sent, child, app,
    say: (data, over = {}) => fire('message', { source: child, origin: 'null', data, ...over }),
    pick(sky) { page.sky = sky; fire('skin:sky', { detail: { choice: sky, sky } }) },
    listening: (type) => (listeners.get(type) || []).length,
  }
}

beforeEach(() => { page = { sky: 'day' } })

test('a sky change reaches a loaded frame as one colours-only message', async () => {
  const f = mount()
  f.say({ v: 1, type: 'ready' })
  await tick()
  assert.deepEqual(f.sent.map((m) => m.type), ['init'])
  assert.equal(f.sent[0].payload.theme.sky, 'day')
  assert.equal(f.sent[0].payload.theme.dark, false)

  f.pick('night')
  assert.deepEqual(f.sent.map((m) => m.type), ['init', 'theme'])
  const msg = f.sent[1]
  assert.equal(msg.payload.bg, '#120a1c')
  assert.equal(msg.payload.link, '#f1c48b')
  assert.equal(msg.payload.dark, true)
  assert.equal(msg.payload.sky, 'night')
  // 沙箱 frame 的 origin 是 "null"，写站点自己的 origin 浏览器会直接丢掉
  assert.equal(msg.target, '*')
  assert.equal(msg.nonce, f.sent[0].nonce)
  assert.doesNotMatch(JSON.stringify(msg), /csrf|demo|nickname/)
  f.app.unmount()
})

test('nothing is sent before the frame has its nonce; init already carries the colours', async () => {
  const f = mount()
  f.pick('night')
  assert.deepEqual(f.sent, [])
  f.say({ v: 1, type: 'ready' })
  f.pick('night') // 握手还在读会话
  assert.deepEqual(f.sent, [])
  await tick()
  assert.deepEqual(f.sent.map((m) => [m.type, m.payload.theme.sky]), [['init', 'night']])
  f.app.unmount()
})

test('only the frame itself can complete the handshake', async () => {
  const f = mount()
  f.say({ v: 1, type: 'ready' }, { source: {} })
  f.say({ v: 1, type: 'ready' }, { origin: 'https://evil.example' })
  await tick()
  f.pick('night')
  assert.deepEqual(f.sent, [])
  f.app.unmount()
})

test('a closed plugin page stops listening', async () => {
  const f = mount()
  f.say({ v: 1, type: 'ready' })
  await tick()
  f.app.unmount()
  assert.equal(f.listening('skin:sky'), 0)
  assert.equal(f.listening('message'), 0)
})
