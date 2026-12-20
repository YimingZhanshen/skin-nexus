// webauthn.js — minimal WebAuthn ceremony glue for passkeys (M6).
// navigator.credentials speaks binary buffers while the server exchanges
// base64url JSON; the conversions stay explicit and pure so node tests can
// exercise them without a browser.
export function b64urlToBuf(value) {
  const padded = String(value || '').replace(/-/g, '+').replace(/_/g, '/')
  const pad = padded.length % 4 === 0 ? '' : '='.repeat(4 - (padded.length % 4))
  const bin = atob(padded + pad)
  const bytes = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
  return bytes.buffer
}

export function bufToB64url(buffer) {
  const bytes = buffer instanceof Uint8Array ? buffer : new Uint8Array(buffer)
  let bin = ''
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i])
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

export function passkeySupported() {
  return typeof window !== 'undefined' && typeof navigator !== 'undefined' &&
    typeof window.PublicKeyCredential === 'function' &&
    !!(navigator.credentials &&
      typeof navigator.credentials.create === 'function' &&
      typeof navigator.credentials.get === 'function')
}

function decodeDescriptor(descriptor) {
  return { ...descriptor, id: b64urlToBuf(descriptor.id) }
}

function publicKeyOf(options) {
  const pk = options && options.publicKey ? options.publicKey : options
  if (!pk || typeof pk !== 'object' || !pk.challenge) throw new Error('invalid passkey options')
  return pk
}

// decodeCreationOptions turns the server's CredentialCreation JSON into the
// PublicKeyCredentialCreationOptions the browser call expects.
export function decodeCreationOptions(options) {
  const pk = publicKeyOf(options)
  const out = {
    ...pk,
    challenge: b64urlToBuf(pk.challenge),
    pubKeyCredParams: Array.isArray(pk.pubKeyCredParams) ? pk.pubKeyCredParams.map((p) => ({ ...p })) : [],
    excludeCredentials: (pk.excludeCredentials || []).map(decodeDescriptor),
  }
  if (pk.user) out.user = { ...pk.user, id: b64urlToBuf(pk.user.id) }
  return out
}

export function decodeRequestOptions(options) {
  const pk = publicKeyOf(options)
  return {
    ...pk,
    challenge: b64urlToBuf(pk.challenge),
    allowCredentials: (pk.allowCredentials || []).map(decodeDescriptor),
  }
}

// attestationJSON / assertionJSON serialize a browser credential into the
// JSON the server's WebAuthn parser reads (base64url everywhere).
export function attestationJSON(cred) {
  const rawId = bufToB64url(cred.rawId)
  return {
    id: rawId,
    rawId,
    type: cred.type || 'public-key',
    response: {
      clientDataJSON: bufToB64url(cred.response.clientDataJSON),
      attestationObject: bufToB64url(cred.response.attestationObject),
      transports: typeof cred.response.getTransports === 'function' ? cred.response.getTransports() : [],
    },
    clientExtensionResults: typeof cred.getClientExtensionResults === 'function' ? cred.getClientExtensionResults() : {},
  }
}

export function assertionJSON(cred) {
  const rawId = bufToB64url(cred.rawId)
  const userHandle = cred.response.userHandle ? bufToB64url(cred.response.userHandle) : ''
  return {
    id: rawId,
    rawId,
    type: cred.type || 'public-key',
    response: {
      clientDataJSON: bufToB64url(cred.response.clientDataJSON),
      authenticatorData: bufToB64url(cred.response.authenticatorData),
      signature: bufToB64url(cred.response.signature),
      userHandle,
    },
    clientExtensionResults: typeof cred.getClientExtensionResults === 'function' ? cred.getClientExtensionResults() : {},
  }
}

export async function createPasskey(options) {
  const publicKey = decodeCreationOptions(options)
  const cred = await navigator.credentials.create({ publicKey })
  return attestationJSON(cred)
}

export async function getPasskey(options) {
  const publicKey = decodeRequestOptions(options)
  const cred = await navigator.credentials.get({ publicKey })
  return assertionJSON(cred)
}
