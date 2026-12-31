// Thin fetch wrapper: same-origin cookies, JSON in/out.
import { fetchWithTimeout } from './net.js'
import { describe, transportError } from './errors.js'
import { captureSessionVersion } from './session.js'

async function req(method, path, body, timeoutMS = 15000, extraHeaders = null) {
  const opts = { method, headers: {} }
  if (extraHeaders) Object.assign(opts.headers, extraHeaders)
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json'
    opts.body = JSON.stringify(body)
  }
  // The response belongs to the session that sent the request. Tagging the
  // error here is what lets guard401 discard a late 401 from the previous
  // account without every page having to thread an epoch by hand.
  const sessionEpoch = captureSessionVersion()
  const res = await fetchWithTimeout(path, opts, timeoutMS)
  if (res.status === 204) return null
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    // OIDC errors are {error}-only and some 401s are empty-bodied (review UI
    // P1): surface every message variant and carry the status for callers.
    const err = new Error(describe(data, res.status))
    err.status = res.status
    err.data = data
    err.sessionEpoch = sessionEpoch
    // The verification gate can close underneath an open page: a grace window
    // expires, or the operator switches the option on mid-session. Components
    // should not each learn that code, so the transport tells the shell and
    // the shell re-reads /me — the one place the verdict lives.
    if (data && data.code === 'auth.email_verify_required' && gateWatch.onVerifyRequired) {
      gateWatch.onVerifyRequired()
    }
    throw err
  }
  return data
}

// Shell hook for the verification gate (see req()). App.vue assigns it during
// boot; unset means nobody is listening, which is correct for plugin frames and
// for tests that drive the transport directly.
export const gateWatch = { onVerifyRequired: null }

// Captcha (M4): the solved token rides in X-Captcha-Response, the header the
// three guarded doors read. No token = no header (the server answers
// captcha.required).
const captchaHeaders = (token) => (token ? { 'X-Captcha-Response': token } : null)

export const api = {
  me: () => req('GET', '/api/v1/me'),
  // Public capability flags: invite field required-or-absent on register,
  // email field + forgot flow available-or-hidden (A1 UX 收敛).
  siteConfig: () => req('GET', '/api/v1/site-config'),
  login: (identifier, password, captchaToken = '') => req('POST', '/api/v1/login', { identifier, password }, 15000, captchaHeaders(captchaToken)),
  login2fa: (code) => req('POST', '/api/v1/login/2fa', { code }),
  register: (email, nickname, password, invitationCode, pluginData, captchaToken = '') => req('POST', '/api/v1/register', { email, nickname, password, invitationCode, pluginData }, 15000, captchaHeaders(captchaToken)),
  logout: () => req('POST', '/api/v1/logout'),
  changePassword: (currentPassword, newPassword) => req('POST', '/api/v1/me/password', { currentPassword, newPassword }),
  // A1 找回密码: forgot 恒 200（防邮箱枚举，未配置邮件时 503）；reset 消费
  // 单次令牌，失败统一「链接无效或已过期」。
  forgotPassword: (email, captchaToken = '') => req('POST', '/api/v1/password/forgot', { email }, 15000, captchaHeaders(captchaToken)),
  resetPassword: (token, password) => req('POST', '/api/v1/password/reset', { token, password }),
  // 邮箱验证 (2026-11-02): verify 只发给当前登录账号自己填的邮箱；confirm 是
  // 单次令牌，失败一律同一句话（不透露令牌属于哪种失败）。
  requestEmailVerification: () => req('POST', '/api/v1/email/verify'),
  confirmEmailVerification: (token) => req('POST', '/api/v1/email/confirm', { token }),
  // Third-party login (M5): the core owns the round-trip; the page only asks
  // for the authorize URL and hands the browser to the provider.
  externalStart: (plugin, provider, body = {}) =>
    req('POST', `/api/v1/auth/external/${encodeURIComponent(plugin)}/${encodeURIComponent(provider)}/start`, body),
  externalIdentities: () => req('GET', '/api/v1/me/external-identities'),
  unlinkExternalIdentity: (id) => req('DELETE', `/api/v1/me/external-identities/${encodeURIComponent(id)}`),
  // Passkeys (M6): credential management + discoverable passkey sign-in.
  passkeys: () => req('GET', '/api/v1/me/passkeys'),
  passkeyRegisterBegin: (name) => req('POST', '/api/v1/me/passkeys/register/begin', { name }),
  passkeyRegisterFinish: (attestation) => req('POST', '/api/v1/me/passkeys/register/finish', attestation),
  passkeyRename: (id, name) => req('PATCH', `/api/v1/me/passkeys/${encodeURIComponent(id)}`, { name }),
  passkeyDelete: (id) => req('DELETE', `/api/v1/me/passkeys/${encodeURIComponent(id)}`),
  loginPasskeyBegin: () => req('POST', '/api/v1/login/passkey/begin'),
  loginPasskeyFinish: (assertion) => req('POST', '/api/v1/login/passkey/finish', assertion),
  // 站内通知 (2026-11-02): inbox 列表（分页 / 只看未读）与标记已读。
  notifications: (page, perPage, unread) =>
    req('GET', `/api/v1/me/notifications?page=${Number(page) || 1}&perPage=${Number(perPage) || 20}${unread ? '&unread=1' : ''}`),
  markNotificationsRead: (body) => req('POST', '/api/v1/me/notifications/read', body),
  myReports: (page, perPage) =>
    req('GET', `/api/v1/me/reports?page=${Number(page) || 1}&perPage=${Number(perPage) || 20}`),
  closet: (page = 1, pageSize = 50, q = '', type = '') => req('GET',
    `/api/v1/me/closet?page=${Number(page) || 1}&pageSize=${Number(pageSize) || 50}`
    + (q ? `&q=${encodeURIComponent(q)}` : '') + (type ? `&type=${type}` : '')),
  // The set a player may wear: the user's closet, filtered to one type. Paged
  // and searchable because the picker is a modal over a list that gets long.
  wearable: (type, q = '', page = 1, pageSize = 12) => req('GET',
    `/api/v1/me/wearable?type=${type === 'cape' ? 'cape' : 'skin'}`
    + `&page=${Number(page) || 1}&pageSize=${Number(pageSize) || 12}`
    + (q ? `&q=${encodeURIComponent(q)}` : '')),
  closetAdd: (textureId, itemName = '') => req('POST', '/api/v1/me/closet', { textureId, itemName }),
  closetRename: (id, itemName) => req('PUT', `/api/v1/me/closet/${id}`, { itemName }),
  closetRemove: (id) => req('DELETE', `/api/v1/me/closet/${id}`),
  players: () => req('GET', '/api/v1/me/players'),
  createPlayer: (name) => req('POST', '/api/v1/me/players', { name }),
  textures: (page = 1, pageSize = 50, q = '', type = '') => req('GET',
    `/api/v1/me/textures?page=${Number(page) || 1}&pageSize=${Number(pageSize) || 50}`
    + (q ? `&q=${encodeURIComponent(q)}` : '') + (type ? `&type=${type}` : '')),
  // 彻底删除自己的材质：不带 force 时若仍被角色/衣柜/头像引用会返回 409 并
  // 附上引用清单，由用户在确认后带 force 重试。
  textureDelete: (tid, force = false) => req('DELETE', `/api/v1/me/textures/${tid}${force ? '?force=1' : ''}`),
  setSkin: (pid, textureId) => req('PUT', `/api/v1/me/players/${pid}/skin`, { textureId }),
  setCape: (pid, textureId) => req('PUT', `/api/v1/me/players/${pid}/cape`, { textureId }),
  // User-center self-service (A 级批次): profile edit / account delete /
  // avatar / own-player rename+delete.
  updateProfile: (nickname, email) => req('PUT', '/api/v1/me/profile', { nickname, email }),
  deleteAccount: (password) => req('DELETE', '/api/v1/me', { password }),
  // Account security (M3): TOTP enrollment, recent-password re-auth for
  // sensitive actions, and the login-device list.
  totpSetup: (password) => req('POST', '/api/v1/me/2fa/setup', { password }),
  totpEnable: (code) => req('POST', '/api/v1/me/2fa/enable', { code }),
  totpDisable: (password) => req('POST', '/api/v1/me/2fa/disable', { password }),
  totpBackupCodes: (password) => req('POST', '/api/v1/me/2fa/backup-codes', { password }),
  reauth: (password, code = '') => req('POST', '/api/v1/me/reauth', code ? { password, code } : { password }),
  sessions: () => req('GET', '/api/v1/me/sessions'),
  revokeSession: (id) => req('DELETE', `/api/v1/me/sessions/${encodeURIComponent(id)}`),
  revokeOtherSessions: () => req('POST', '/api/v1/me/sessions/revoke-others'),
  setAvatar: (textureId) => req('PUT', '/api/v1/me/avatar', { textureId }),
  resetAvatar: () => req('DELETE', '/api/v1/me/avatar'),
  renamePlayer: (pid, name) => req('PUT', `/api/v1/me/players/${pid}/name`, { name }),
  deletePlayer: (pid) => req('DELETE', `/api/v1/me/players/${pid}`),
  // Skinlib (public library). Like = closet add (blessing semantics).
  skinlib: (params = {}) => {
    const qs = new URLSearchParams()
    for (const [k, v] of Object.entries(params)) {
      if (v !== '' && v !== undefined && v !== null) qs.set(k, v)
    }
    const s = qs.toString()
    return req('GET', `/api/v1/skinlib${s ? `?${s}` : ''}`)
  },
  skinlibLike: (tid) => req('POST', `/api/v1/skinlib/${tid}/like`),
  skinlibUnlike: (tid) => req('DELETE', `/api/v1/skinlib/${tid}/like`),
  skinlibPatch: (tid, body) => req('PATCH', `/api/v1/skinlib/${tid}`, body),
}

// OIDC device flow + authorized-apps management.
export const oidc = {
  deviceInfo: (userCode) => req('GET', `/api/v1/oidc/device/info?user_code=${encodeURIComponent(userCode)}`),
  deviceSubmit: (userCode, decision, pid) => req('POST', '/api/v1/oidc/device/submit', { user_code: userCode, decision, pid }),
  tokens: () => req('GET', '/api/v1/oidc/tokens'),
  revokeToken: (body) => req('POST', '/api/v1/oidc/tokens/revoke', body),
}

// MUA Union member surface (routes exist only when the module is enabled).
export const union = {
  servers: () => req('GET', '/api/v1/union/servers'),
  securityLevel: () => req('GET', '/api/v1/union/security-level'),
  detail: (uuid) => req('GET', `/api/v1/union/detail?uuid=${encodeURIComponent(uuid)}`),
  unmapped: (name) => req('GET', `/api/v1/union/unmapped?name=${encodeURIComponent(name)}`),
  bind: (uuid) => req('POST', '/api/v1/union/bind', { uuid }),
  bindto: (uuid, token) => req('POST', '/api/v1/union/bindto', { uuid, token }),
  unbind: (uuid) => req('POST', '/api/v1/union/unbind', { uuid }),
  remapuuid: (me, target) => req('POST', '/api/v1/union/remapuuid', { me, target }),
}

// Off-campus invitation requests (docs/invite-applications.md). Review is bound
// to the administrator's own session: cookie only, never a machine token. An
// approval carries no publicReason — the server refuses one that does.
const applicationPath = (ref) => `/api/admin/v1/invite-applications/${encodeURIComponent(ref)}`
export const inviteApplications = {
  list: (status, page, perPage) => req('GET',
    `/api/admin/v1/invite-applications?${status ? `status=${encodeURIComponent(status)}&` : ''}page=${Number(page) || 1}&perPage=${Number(perPage) || 20}`),
  get: (ref) => req('GET', applicationPath(ref)),
  approve: (ref) => req('POST', `${applicationPath(ref)}/decision`, { decision: 'approved' }),
  reject: (ref, publicReason) => req('POST', `${applicationPath(ref)}/decision`, { decision: 'rejected', publicReason }),
}

// The model is not sent: the server reads it from the pixels, so the upload
// cannot claim an arm width the file does not have.
export function uploadTexture(type, file, description, pluginData, meta = {}) {
  return new Promise((resolve, reject) => {
    const fd = new FormData()
    fd.append('type', type)
    fd.append('file', file)
    if (description) fd.append('description', description)
    if (meta.detail) fd.append('detail', meta.detail)
    fd.append('source', meta.source || '')
    if (meta.sourceUrl) fd.append('sourceUrl', meta.sourceUrl)
    fd.append('public', meta.public === false ? 'false' : 'true')
    if (pluginData && Object.keys(pluginData).length) fd.append('pluginData', JSON.stringify(pluginData))

    const xhr = new XMLHttpRequest()
    xhr.open('POST', '/api/v1/me/textures')
    xhr.withCredentials = true
    xhr.timeout = 60000
    if (xhr.upload && meta.onProgress) {
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable) meta.onProgress(Math.round((e.loaded / e.total) * 100))
      }
    }
    xhr.onload = () => {
      let data = {}
      try { data = JSON.parse(xhr.responseText || '{}') } catch { /* non-JSON error page */ }
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(data)
        return
      }
      const err = new Error(describe(data, xhr.status))
      err.status = xhr.status
      err.data = data
      reject(err)
    }
    xhr.onerror = () => reject(new Error(transportError('network')))
    xhr.ontimeout = () => reject(new Error(transportError('networkTimeout')))
    xhr.send(fd)
  })
}
