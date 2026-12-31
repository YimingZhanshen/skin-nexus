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
    name: 'passkey-api-test-errors',
    enforce: 'pre',
    resolveId(source) {
      if (source.endsWith('/errors.js') || source === './errors.js') return '\0passkey-api-test-errors'
    },
    load(id) {
      if (id === '\0passkey-api-test-errors') {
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

test('passkey sign-in and management calls hit the M6 routes', async () => {
  const previousFetch = globalThis.fetch
  const calls = []
  globalThis.fetch = async (path, options) => {
    calls.push({ path, options })
    if (path === '/api/v1/login/passkey/begin') {
      return jsonResponse(200, { publicKey: { challenge: 'AQID', rp: { id: 'skin.test' } }, mediation: '' })
    }
    if (path === '/api/v1/login/passkey/finish') {
      return jsonResponse(200, { id: 3, nickname: 'Nia', permission: 0 })
    }
    if (path === '/api/v1/me/passkeys') {
      return jsonResponse(200, [{ id: 1, name: 'Laptop', created_at: '2026-12-20T00:00:00Z' }])
    }
    if (path === '/api/v1/me/passkeys/register/begin') {
      return jsonResponse(200, { publicKey: { challenge: 'AQID' } })
    }
    if (path === '/api/v1/me/passkeys/register/finish') {
      return jsonResponse(201, { id: 2, name: 'Phone' })
    }
    return jsonResponse(200, { ok: true })
  }
  try {
    const options = await api.loginPasskeyBegin()
    assert.equal(calls[0].path, '/api/v1/login/passkey/begin')
    assert.equal(calls[0].options.method, 'POST')
    assert.equal(calls[0].options.body, undefined)
    assert.equal('Content-Type' in calls[0].options.headers, false)
    assert.equal(options.publicKey.challenge, 'AQID')

    const assertion = { id: 'AQID', rawId: 'AQID', type: 'public-key', response: { clientDataJSON: 'x' } }
    const logged = await api.loginPasskeyFinish(assertion)
    assert.equal(calls[1].path, '/api/v1/login/passkey/finish')
    assert.equal(calls[1].options.method, 'POST')
    assert.deepEqual(JSON.parse(calls[1].options.body), assertion)
    assert.equal(logged.nickname, 'Nia')

    const list = await api.passkeys()
    assert.equal(calls[2].path, '/api/v1/me/passkeys')
    assert.equal(calls[2].options.method, 'GET')
    assert.equal(list[0].name, 'Laptop')

    await api.passkeyRegisterBegin('Phone')
    assert.equal(calls[3].path, '/api/v1/me/passkeys/register/begin')
    assert.equal(calls[3].options.method, 'POST')
    assert.deepEqual(JSON.parse(calls[3].options.body), { name: 'Phone' })

    const attestation = { id: 'BAUG', rawId: 'BAUG', type: 'public-key', response: { clientDataJSON: 'y' } }
    const created = await api.passkeyRegisterFinish(attestation)
    assert.equal(calls[4].path, '/api/v1/me/passkeys/register/finish')
    assert.deepEqual(JSON.parse(calls[4].options.body), attestation)
    assert.equal(created.id, 2)

    await api.passkeyRename(2, 'Work phone')
    assert.equal(calls[5].path, '/api/v1/me/passkeys/2')
    assert.equal(calls[5].options.method, 'PATCH')
    assert.deepEqual(JSON.parse(calls[5].options.body), { name: 'Work phone' })

    // Path segments stay URL-encoded so a slash cannot forge a deeper route.
    await api.passkeyRename('a/b', 'x')
    assert.equal(calls[6].path, '/api/v1/me/passkeys/a%2Fb')

    await api.passkeyDelete(2)
    assert.equal(calls[7].path, '/api/v1/me/passkeys/2')
    assert.equal(calls[7].options.method, 'DELETE')
    assert.equal(calls[7].options.body, undefined)
    assert.equal('Content-Type' in calls[7].options.headers, false)
  } finally {
    globalThis.fetch = previousFetch
  }
})

test('passkey errors carry status and code for last-method and disabled handling', async () => {
  const previousFetch = globalThis.fetch
  let reply = { status: 409, code: 'passkey.last_method', message: 'only way in' }
  globalThis.fetch = async () => jsonResponse(reply.status, { error: true, code: reply.code, message: reply.message })
  try {
    await assert.rejects(() => api.passkeyDelete(9), (e) => {
      assert.equal(e.status, 409)
      assert.equal(e.data.code, 'passkey.last_method')
      return true
    })
    reply = { status: 403, code: 'passkey.disabled', message: 'off' }
    await assert.rejects(() => api.loginPasskeyBegin(), (e) => {
      assert.equal(e.status, 403)
      assert.equal(e.data.code, 'passkey.disabled')
      return true
    })
  } finally {
    globalThis.fetch = previousFetch
  }
})
