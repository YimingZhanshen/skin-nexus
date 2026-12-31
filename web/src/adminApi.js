// Browser administration is session-only. Machine tokens remain a backend API
// contract for cookie-less clients, but are never persisted or sent here.
import { fetchWithTimeout } from './net.js'
import { describe } from './errors.js'
import { captureSessionVersion, clearLegacyAdminToken, guard401 } from './session.js'

clearLegacyAdminToken()

export async function fetchJSON(path, opts, timeoutMS = 20000) {
  // Also remove a key written by an older open tab; it is never read or sent.
  clearLegacyAdminToken()
  const epoch = captureSessionVersion()
  const headers = {}
  for (const [key, value] of Object.entries((opts && opts.headers) || {})) {
    if (key.toLowerCase() !== 'x-admin-token') headers[key] = value
  }
  const res = await fetchWithTimeout(path, { ...opts, credentials: 'same-origin', headers }, timeoutMS)
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    const err = new Error(describe(data, res.status))
    err.status = res.status
    err.data = data
    guard401(err, epoch)
    throw err
  }
  return data
}

// Download a same-origin file (diagnostics archive): the same session guard as
// fetchJSON, then hand the blob to the browser under the server's filename.
export async function downloadFile(path, fallbackName, timeoutMS = 60000) {
  clearLegacyAdminToken()
  const epoch = captureSessionVersion()
  const res = await fetchWithTimeout(path, { credentials: 'same-origin' }, timeoutMS)
  if (!res.ok) {
    const data = await res.json().catch(() => ({}))
    const err = new Error(describe(data, res.status))
    err.status = res.status
    err.data = data
    guard401(err, epoch)
    throw err
  }
  const cd = res.headers.get('content-disposition') || ''
  const m = cd.match(/filename="?([^";]+)"?/i)
  const name = (m && m[1]) || fallbackName
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
  return name
}
