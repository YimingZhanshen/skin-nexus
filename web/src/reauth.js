// Recent-password proof for sensitive actions (M3). The server answers
// `auth.reauth_required` when the current session has not passed a password
// (+ TOTP code) check in the last 10 minutes; callers then await
// promptReauth(totpEnabled), retrying the action once it resolves true.
//
// One prompt at a time: a second caller while the dialog is open supersedes
// the first (which resolves false, so it can bail cleanly).
import { reactive } from 'vue'
import { api } from './api.js'

const state = reactive({ open: false, totpEnabled: false })
let resolver = null

export const reauthState = state

export function promptReauth(totpEnabled = false) {
  return new Promise((resolve) => {
    if (resolver) resolver(false)
    resolver = resolve
    state.totpEnabled = !!totpEnabled
    state.open = true
  })
}

export async function submitReauth(password, code) {
  await api.reauth(password, code)
}

export function resolveReauth(ok) {
  state.open = false
  const r = resolver
  resolver = null
  if (r) r(!!ok)
}
