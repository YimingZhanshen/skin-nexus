// The one place that decides whether a string is an application's public id.
// A ref reaches the UI from two untrusted-shaped sources — a notification row
// and the address bar — and both end up inside a URL, so nothing is spliced
// into a link or a request path before it has passed this exact shape.
export const APPLICATIONS_PATH = '/admin/invite-applications'

const REF = /^[0-9a-f]{16}$/

export function isApplicationRef(ref) {
  return typeof ref === 'string' && REF.test(ref)
}

export function applicationURL(ref) {
  return isApplicationRef(ref) ? `${APPLICATIONS_PATH}?ref=${ref}` : APPLICATIONS_PATH
}

// The review link a notification may offer, or '' when it may not offer one.
export function applicationLink(n) {
  return n && n.kind === 'invite.application' && isApplicationRef(n.ref) ? applicationURL(n.ref) : ''
}
