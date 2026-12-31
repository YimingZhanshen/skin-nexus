import test from 'node:test'
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'

const vite = await createServer({
  root: fileURLToPath(new URL('../../', import.meta.url)),
  configFile: false,
  server: { middlewareMode: true, hmr: false, ws: false },
  appType: 'custom',
  plugins: [{
    name: 'captcha-api-test-errors',
    enforce: 'pre',
    resolveId(source) {
      if (source.endsWith('/errors.js') || source === './errors.js') return '\0captcha-api-test-errors'
    },
    load(id) {
      if (id === '\0captcha-api-test-errors') {
        return 'export function describe(data,status){return data.message || `HTTP ${status}`}; export function transportError(){return "network"}'
      }
    },
  }],
})
const { api } = await vite.ssrLoadModule('/src/api.js')
await vite.close()

function jsonResponse(status, body) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

test('login, register and forgotPassword carry X-Captcha-Response only when a token is given', async () => {
  const previousFetch = globalThis.fetch
  const calls = []
  globalThis.fetch = async (path, options) => {
    calls.push({ path, options })
    return jsonResponse(200, { ok: true })
  }
  try {
    await api.login('alice', 'pw', 'tok-login')
    await api.register('a@b.co', 'nick', 'password123', '', {}, 'tok-register')
    await api.forgotPassword('a@b.co', 'tok-forgot')
    assert.deepEqual(calls.map((c) => c.options.headers['X-Captcha-Response']), ['tok-login', 'tok-register', 'tok-forgot'])
    assert.equal(calls[0].options.headers['Content-Type'], 'application/json')
    assert.deepEqual(JSON.parse(calls[0].options.body), { identifier: 'alice', password: 'pw' })
    assert.deepEqual(JSON.parse(calls[1].options.body), { email: 'a@b.co', nickname: 'nick', password: 'password123', invitationCode: '', pluginData: {} })
    assert.deepEqual(JSON.parse(calls[2].options.body), { email: 'a@b.co' })

    calls.length = 0
    await api.login('alice', 'pw')
    await api.forgotPassword('a@b.co')
    assert.equal('X-Captcha-Response' in calls[0].options.headers, false)
    assert.equal('X-Captcha-Response' in calls[1].options.headers, false)
  } finally {
    globalThis.fetch = previousFetch
  }
})
