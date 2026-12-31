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
    name: 'external-api-test-errors',
    enforce: 'pre',
    resolveId(source) {
      if (source.endsWith('/errors.js') || source === './errors.js') return '\0external-api-test-errors'
    },
    load(id) {
      if (id === '\0external-api-test-errors') {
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

test('external start, identities list and unlink hit the M5 routes', async () => {
  const previousFetch = globalThis.fetch
  const calls = []
  globalThis.fetch = async (path, options) => {
    calls.push({ path, options })
    if (path === '/api/v1/auth/external/sso/acme/start') {
      return jsonResponse(200, { redirect_url: 'https://idp.example.com/authorize?state=abc' })
    }
    if (path === '/api/v1/me/external-identities') {
      return jsonResponse(200, [{ id: 4, plugin: 'sso', provider: 'acme', label: 'Acme SSO' }])
    }
    return jsonResponse(200, { ok: true })
  }
  try {
    const started = await api.externalStart('sso', 'acme', { intent: 'login', next: '/user/closet' })
    assert.equal(started.redirect_url, 'https://idp.example.com/authorize?state=abc')
    assert.equal(calls[0].options.method, 'POST')
    assert.equal(calls[0].options.headers['Content-Type'], 'application/json')
    assert.deepEqual(JSON.parse(calls[0].options.body), { intent: 'login', next: '/user/closet' })

    // Path segments are URL-encoded so a slash cannot forge a deeper route.
    await api.externalStart('a/b', 'c d', { intent: 'link' })
    assert.equal(calls[1].path, '/api/v1/auth/external/a%2Fb/c%20d/start')
    assert.deepEqual(JSON.parse(calls[1].options.body), { intent: 'link' })

    const list = await api.externalIdentities()
    assert.equal(calls[2].path, '/api/v1/me/external-identities')
    assert.equal(calls[2].options.method, 'GET')
    assert.equal(list[0].label, 'Acme SSO')

    await api.unlinkExternalIdentity(4)
    assert.equal(calls[3].path, '/api/v1/me/external-identities/4')
    assert.equal(calls[3].options.method, 'DELETE')
    assert.equal(calls[3].options.body, undefined)
    assert.equal('Content-Type' in calls[3].options.headers, false)
  } finally {
    globalThis.fetch = previousFetch
  }
})

test('external unlink errors carry status and code for last-method handling', async () => {
  const previousFetch = globalThis.fetch
  globalThis.fetch = async () => jsonResponse(409, { error: true, code: 'external.last_method', message: 'only way in' })
  try {
    await assert.rejects(() => api.unlinkExternalIdentity(9), (e) => {
      assert.equal(e.status, 409)
      assert.equal(e.data.code, 'external.last_method')
      return true
    })
  } finally {
    globalThis.fetch = previousFetch
  }
})
