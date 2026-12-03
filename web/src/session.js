// Session-wide unauthorized notifier: pages call notifyUnauthorized() when a
// 401 hits their guard; App.vue registered the handler that drops the shell
// back to the login card (review P1-6 semantics, now cross-component).
let handler = null
// A request belongs to the account/session that started it. Account replacement,
// login and logout advance this monotonic epoch so a late 401 from the previous
// cookie cannot sign out the newly selected account.
let sessionVersion = 0
export function captureSessionVersion() { return sessionVersion }
export function bumpSessionVersion() { return ++sessionVersion }
export function setUnauthorizedHandler(fn) {
  const previous = handler
  handler = fn
  // App may be mounted more than once in tests or embedded shells. Restoring
  // must not overwrite a newer handler installed after this one.
  return () => { if (handler === fn) handler = previous }
}
export function notifyUnauthorized() { if (handler) handler() }

export function clearLegacyAdminToken() {
  try {
    if (typeof localStorage !== 'undefined' && typeof localStorage.removeItem === 'function') {
      localStorage.removeItem('admin_token')
    }
  } catch { /* blocked storage must not break the session flow */ }
}

export function isSessionLoss(e) {
  return !!e && (e.status === 401 || (e.status === 403 && e.data && e.data.code === 'admin.token_invalid'))
}

// Shared session-loss guard for page-level catch blocks: true when the error
// invalidated the session (caller should stop its own error toast). The epoch
// is either passed explicitly (admin transports) or carried on the error by
// api.js at send time, so a page that simply calls guard401(e) still cannot
// sign out the account that replaced the one the request belonged to.
export function guard401(e, epoch) {
  if (!isSessionLoss(e)) return false
  const started = epoch !== undefined ? epoch : (e && e.sessionEpoch)
  if (started !== undefined && started !== sessionVersion) return false
  notifyUnauthorized()
  return true
}
