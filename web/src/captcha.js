// captcha.js — on-demand script loader for CaptchaWidget.vue (M4).
//
// Explicit rendering only: each provider exposes render/reset/execute through
// one global (turnstile / hcaptcha / grecaptcha). The script URL is a fixed
// per-provider constant — nothing request-derived reaches it. A failed load
// rejects and drops its cache entry so the widget's retry button really
// reloads instead of getting the same rejected promise.

const PROVIDERS = {
  turnstile: {
    global: 'turnstile',
    src: () => 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit',
  },
  hcaptcha: {
    global: 'hcaptcha',
    src: (lang) => `https://js.hcaptcha.com/1/api.js?render=explicit${lang ? `&hl=${encodeURIComponent(lang)}` : ''}`,
  },
  recaptcha: {
    global: 'grecaptcha',
    src: (lang) => `https://www.recaptcha.net/recaptcha/api.js?render=explicit${lang ? `&hl=${encodeURIComponent(lang)}` : ''}`,
  },
}

export const CAPTCHA_PROVIDERS = Object.keys(PROVIDERS)

export function captchaProviderName(provider) {
  return { turnstile: 'Cloudflare Turnstile', hcaptcha: 'hCaptcha', recaptcha: 'reCAPTCHA' }[provider] || provider
}

const pending = new Map()

export function loadCaptchaScript(provider, lang = '') {
  const def = PROVIDERS[provider]
  if (!def) return Promise.reject(new Error('unknown captcha provider'))
  const existing = window[def.global]
  if (existing && typeof existing.render === 'function') return Promise.resolve(existing)
  const key = `${provider}|${lang}`
  if (pending.has(key)) return pending.get(key)
  const p = new Promise((resolve, reject) => {
    const script = document.createElement('script')
    script.src = def.src(lang)
    script.async = true
    script.defer = true
    let settled = false
    const settle = (fn, arg, failed) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      script.onload = null
      script.onerror = null
      if (failed) script.remove()
      fn(arg)
    }
    const timer = setTimeout(() => settle(reject, new Error('captcha script timeout'), true), 12000)
    script.onload = () => {
      const api = window[def.global]
      if (api && typeof api.render === 'function') settle(resolve, api, false)
      else settle(reject, new Error('captcha script loaded without its API'), true)
    }
    script.onerror = () => settle(reject, new Error('captcha script load failed'), true)
    document.head.appendChild(script)
  })
  pending.set(key, p)
  p.catch(() => { if (pending.get(key) === p) pending.delete(key) })
  return p
}
