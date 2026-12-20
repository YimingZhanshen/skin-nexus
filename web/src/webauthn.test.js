import test from 'node:test'
import assert from 'node:assert/strict'
import {
  assertionJSON, attestationJSON, b64urlToBuf, bufToB64url,
  decodeCreationOptions, decodeRequestOptions, passkeySupported,
} from './webauthn.js'

const buf = (...bytes) => new Uint8Array(bytes).buffer
const bytesOf = (buffer) => Array.from(new Uint8Array(buffer))

test('base64url helpers round-trip arbitrary bytes without padding', () => {
  assert.equal(bufToB64url(buf(1, 2, 3)), 'AQID')
  assert.deepEqual(bytesOf(b64urlToBuf('AQID')), [1, 2, 3])
  const all = [0, 1, 2, 250, 251, 252, 253, 254, 255, 62, 63, 60]
  const encoded = bufToB64url(buf(...all))
  assert.equal(/[+/=]/.test(encoded), false, 'url-safe alphabet without padding')
  assert.deepEqual(bytesOf(b64urlToBuf(encoded)), all)
  assert.deepEqual(bytesOf(b64urlToBuf('')), [])
})

test('passkeySupported stays false outside a browser', () => {
  assert.equal(passkeySupported(), false)
})

test('decodeCreationOptions turns base64url fields into buffers', () => {
  const options = {
    publicKey: {
      challenge: 'AQID',
      rp: { id: 'skin.test', name: 'Skin Test' },
      user: { id: 'AQID', name: 'nia', displayName: 'Nia' },
      pubKeyCredParams: [{ alg: -7, type: 'public-key' }],
      timeout: 60000,
      excludeCredentials: [{ id: 'BAUG', type: 'public-key', transports: ['internal'] }],
      authenticatorSelection: { residentKey: 'required' },
      attestation: 'none',
    },
    mediation: '',
  }
  const pk = decodeCreationOptions(options)
  assert.deepEqual(bytesOf(pk.challenge), [1, 2, 3])
  assert.deepEqual(bytesOf(pk.user.id), [1, 2, 3])
  assert.equal(pk.user.name, 'nia')
  assert.deepEqual(bytesOf(pk.excludeCredentials[0].id), [4, 5, 6])
  assert.deepEqual(pk.excludeCredentials[0].transports, ['internal'])
  assert.equal(pk.rp.id, 'skin.test')
  assert.equal(pk.authenticatorSelection.residentKey, 'required')
  assert.throws(() => decodeCreationOptions({}), /invalid passkey options/)
})

test('decodeRequestOptions accepts the bare publicKey object too', () => {
  const pk = decodeRequestOptions({
    challenge: 'AQID',
    rpId: 'skin.test',
    userVerification: 'preferred',
    allowCredentials: [{ id: 'BAUG', type: 'public-key', transports: ['hybrid'] }],
  })
  assert.deepEqual(bytesOf(pk.challenge), [1, 2, 3])
  assert.deepEqual(bytesOf(pk.allowCredentials[0].id), [4, 5, 6])
  assert.equal(pk.rpId, 'skin.test')
  assert.throws(() => decodeRequestOptions(null), /invalid passkey options/)
})

test('attestationJSON serializes a registration credential for the server', () => {
  const cred = {
    rawId: buf(1, 2, 3),
    type: 'public-key',
    response: {
      clientDataJSON: buf(4, 5),
      attestationObject: buf(6, 7),
      getTransports: () => ['internal', 'hybrid'],
    },
    getClientExtensionResults: () => ({ credProps: { rk: true } }),
  }
  const out = attestationJSON(cred)
  assert.equal(out.id, 'AQID')
  assert.equal(out.rawId, 'AQID')
  assert.equal(out.type, 'public-key')
  assert.equal(out.response.clientDataJSON, bufToB64url(buf(4, 5)))
  assert.equal(out.response.attestationObject, bufToB64url(buf(6, 7)))
  assert.deepEqual(out.response.transports, ['internal', 'hybrid'])
  assert.deepEqual(out.clientExtensionResults, { credProps: { rk: true } })
})

test('assertionJSON serializes an assertion credential including userHandle', () => {
  const cred = {
    rawId: buf(1, 2, 3),
    type: 'public-key',
    response: {
      clientDataJSON: buf(4, 5),
      authenticatorData: buf(6, 7),
      signature: buf(8, 9, 10),
      userHandle: buf(11, 12),
    },
  }
  const out = assertionJSON(cred)
  assert.equal(out.id, 'AQID')
  assert.equal(out.type, 'public-key')
  assert.equal(out.response.authenticatorData, bufToB64url(buf(6, 7)))
  assert.equal(out.response.signature, bufToB64url(buf(8, 9, 10)))
  assert.equal(out.response.userHandle, bufToB64url(buf(11, 12)))
  assert.deepEqual(out.clientExtensionResults, {})

  const noHandle = assertionJSON({
    rawId: buf(1), type: 'public-key',
    response: { clientDataJSON: buf(2), authenticatorData: buf(3), signature: buf(4), userHandle: null },
  })
  assert.equal(noHandle.response.userHandle, '')
})
