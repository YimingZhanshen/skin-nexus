// viewer-src.js — fixed-name entry (/assets/viewer.js) for the
// server-rendered texture detail page (texturepage.go).
//
// Progressive enhancement contract: the page ships a complete static
// <img> preview that crawlers and no-JS visitors read; this module upgrades
// it into a skinview3d stage (pose, outer layer, spin, cape try-on) and wires
// the like toggle.
// Nothing here is required to understand the page — SEO content lives in
// the server-rendered HTML, not in this file.
//
// skinview3d is dynamically imported only when a canvas is actually present
// (i.e. a skin, not a cape) and WebGL is available, so the ~500 KB chunk
// never loads on cape pages or legacy browsers.
//
// Wording comes from the page, not from this file: texturepage.go injects
// `window.__SKIN_I18N__ = {lang, strings}` from the same catalog that rendered
// the surrounding HTML, so a message cannot come out in the wrong language and
// this module carries no translation table of its own.
const STR = (window.__SKIN_I18N__ && window.__SKIN_I18N__.strings) || {}
const msg = (key) => STR[key] || ''

const still = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches

function webglOK() {
  try {
    const gl = document.createElement('canvas').getContext('webgl2')
    if (!gl) return false
    gl.getExtension('WEBGL_lose_context')?.loseContext() // the probe holds a slot too
    return true
  } catch { return false }
}

async function upgradeViewer() {
  const wrap = document.getElementById('tex-viewer')
  const canvas = wrap && wrap.querySelector('canvas[data-skinview3d]')
  if (!wrap || !canvas || !webglOK()) return // the static preview stays

  try {
    const lib = await import('skinview3d')
    const viewer = new lib.SkinViewer({
      canvas, width: wrap.clientWidth || 320, height: wrap.clientHeight || 420, zoom: 0.78,
    })
    viewer.controls.enableZoom = false // the wheel belongs to the page
    viewer.autoRotate = !still()
    if (!still()) viewer.animation = new lib.IdleAnimation()
    const model = canvas.dataset.model === 'slim' ? 'slim' : 'default'

    // Stop drawing while nobody can see it: scrolled away, tab hidden, or the
    // GPU took the context back.
    let onScreen = true
    let lost = false
    const pace = () => { viewer.renderPaused = !onScreen || document.hidden || lost }
    new IntersectionObserver((list) => { onScreen = list[list.length - 1].isIntersecting; pace() }).observe(wrap)
    document.addEventListener('visibilitychange', pace)
    new ResizeObserver(() => { if (wrap.clientWidth && wrap.clientHeight) viewer.setSize(wrap.clientWidth, wrap.clientHeight) }).observe(wrap)
    canvas.addEventListener('webglcontextlost', () => { lost = true; wrap.classList.remove('ready'); pace() })
    canvas.addEventListener('webglcontextrestored', () => { lost = false; wrap.classList.add('ready'); pace() })

    await viewer.loadSkin(canvas.dataset.texture, { model })
    // Only hide the static preview once the first frame is actually up —
    // a failed load leaves the <img> in place instead of a blank box.
    wrap.classList.add('ready')
    wireStage(viewer, lib)
  } catch {
    /* keep static preview */
  }
}

function wireStage(viewer, lib) {
  const press = (btn, on) => btn.setAttribute('aria-pressed', on ? 'true' : 'false')
  const poses = [...document.querySelectorAll('[data-pose]')]
  for (const btn of poses) {
    btn.addEventListener('click', () => {
      const Move = { idle: lib.IdleAnimation, walk: lib.WalkingAnimation, run: lib.RunningAnimation }[btn.dataset.pose]
      viewer.animation = new Move() // asked for by hand, so it moves even under reduced motion
      poses.forEach((b) => press(b, b === btn))
    })
  }
  const sw = {
    outer: (on) => viewer.playerObject.skin.setOuterLayerVisible(on),
    spin: (on) => { viewer.autoRotate = on },
  }
  for (const btn of document.querySelectorAll('[data-switch]')) {
    if (btn.dataset.switch === 'spin') press(btn, viewer.autoRotate)
    btn.addEventListener('click', () => {
      const on = btn.getAttribute('aria-pressed') !== 'true'
      press(btn, on)
      sw[btn.dataset.switch](on)
    })
  }
  wireCapes(viewer)
}

// Capes come from the public library, the same list anyone can browse. The
// picker disappears when there is nothing in it to try on.
async function wireCapes(viewer) {
  const sel = document.querySelector('[data-capes]')
  if (!sel) return
  try {
    const res = await fetch('/api/v1/skinlib?filter=cape&sort=likes')
    const items = res.ok ? (await res.json()).items || [] : []
    for (const it of items) sel.append(new Option(it.name || '#' + it.tid, it.textureURL))
  } catch { /* handled by the empty check */ }
  if (sel.options.length < 2) { sel.parentElement.hidden = true; sel.parentElement.style.display = 'none'; return }
  sel.addEventListener('change', async () => {
    if (!sel.value) { viewer.loadCape(null); return }
    try { await viewer.loadCape(sel.value) } catch { viewer.loadCape(null); sel.value = '' }
  })
}

function wireLikeButton() {
  const btn = document.querySelector('[data-like]')
  if (!btn) return
  const tid = btn.getAttribute('data-like')
  const countEl = document.getElementById('like-count')
  btn.addEventListener('click', async () => {
    const liked = btn.getAttribute('data-liked') === '1'
    btn.disabled = true
    // 失败可见（2026-10-27 逻辑修复：原静默 return）：按钮旁浮出 3 秒提示
    const tip = (msg) => {
      let el = document.getElementById('like-tip')
      if (!el) {
        el = document.createElement('span')
        el.id = 'like-tip'
        el.setAttribute('role', 'alert')
        btn.parentElement.appendChild(el)
      }
      el.textContent = msg
      setTimeout(() => el.remove(), 3000)
    }
    try {
      const res = await fetch(`/api/v1/skinlib/${tid}/like`, {
        method: liked ? 'DELETE' : 'POST',
        headers: { 'Content-Type': 'application/json' },
      })
      // 401：带 next 回跳，登录后回到本详情页（原直接 /login 丢失上下文）
      if (res.status === 401) {
        location.href = '/login?next=' + encodeURIComponent(location.pathname)
        return
      }
      if (!res.ok) { tip(msg('likeFailed')); return }
      const data = await res.json().catch(() => null)
      btn.setAttribute('data-liked', liked ? '0' : '1')
      btn.classList.toggle('liked', !liked)
      if (data && typeof data.likes === 'number' && countEl) {
        countEl.textContent = String(data.likes)
      }
    } catch { tip(msg('network')) }
    finally { btn.disabled = false }
  })
}

function wireReportButton() {
  const btn = document.getElementById('report-btn')
  const dlg = document.getElementById('report-dialog')
  const form = document.getElementById('report-form')
  if (!btn || !dlg || !form) return
  const err = document.getElementById('report-error')
  const cancel = document.getElementById('report-cancel')
  const show = (msg) => { err.textContent = msg; err.hidden = !msg }
  btn.addEventListener('click', () => { show(''); dlg.showModal() })
  cancel.addEventListener('click', () => dlg.close())
  // 0/500 计数与上传描述同语言：让「选填」的边界可见
  const detail = document.getElementById('report-detail')
  const count = document.getElementById('report-count')
  if (detail && count) {
    detail.addEventListener('input', () => { count.textContent = detail.value.length + ' / 500' })
  }
  form.addEventListener('submit', async (e) => {
    e.preventDefault()
    const tid = btn.getAttribute('data-tid')
    const submit = form.querySelector('button[type="submit"]')
    submit.disabled = true
    show('')
    try {
      const reason = document.getElementById('report-reason').value
      const detail = document.getElementById('report-detail').value.trim()
      const res = await fetch(`/api/v1/skinlib/${encodeURIComponent(tid)}/report`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ reason, detail }),
      })
      if (res.status === 401) {
        location.href = '/login?next=' + encodeURIComponent(location.pathname)
        return
      }
      const data = await res.json().catch(() => ({}))
      if (res.ok) {
        form.replaceChildren(Object.assign(document.createElement('p'), {
          className: 'muted',
          textContent: msg('reportDone'),
        }))
        return
      }
      // data.message stays first: the API answers with its own prose for codes
      // this page does not carry a table entry for.
      show(data.message || (res.status === 409 ? msg('reportDuplicate') : msg('reportFailed')))
    } catch {
      show(msg('network'))
    } finally {
      submit.disabled = false
    }
  })
}

function wireEditButton() {
  const btn = document.getElementById('edit-btn')
  const dlg = document.getElementById('edit-dialog')
  const form = document.getElementById('edit-form')
  if (!btn || !dlg || !form) return
  const err = document.getElementById('edit-error')
  const show = (msg) => { err.textContent = msg; err.hidden = !msg }
  btn.addEventListener('click', () => { show(''); dlg.showModal() })
  document.getElementById('edit-cancel').addEventListener('click', () => dlg.close())
  form.addEventListener('submit', async (e) => {
    e.preventDefault()
    const tid = btn.closest('article')?.querySelector('[data-like]')?.getAttribute('data-like') ||
      location.pathname.split('/').pop()
    const src = document.getElementById('edit-source').value
    const sourceUrl = document.getElementById('edit-source-url').value.trim()
    const body = {
      name: document.getElementById('edit-name').value.trim(),
      detail: document.getElementById('edit-detail').value,
      source: src,
      sourceUrl,
    }
    if ((src === 'derivative' || src === 'repost') && !/^https?:\/\//i.test(sourceUrl)) {
      show(msg('sourceUrlRequired'))
      return
    }
    const submit = form.querySelector('button[type="submit"]')
    submit.disabled = true
    try {
      const res = await fetch(`/api/v1/skinlib/${encodeURIComponent(tid)}`, {
        method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
      })
      if (res.status === 401) { location.href = '/login?next=' + encodeURIComponent(location.pathname); return }
      const data = await res.json().catch(() => ({}))
      if (!res.ok) { show(data.message || msg('saveFailed')); return }
      location.reload()
    } catch { show(msg('network')) }
    finally { submit.disabled = false }
  })
}

upgradeViewer()
wireLikeButton()
wireReportButton()
wireEditButton()
