/* sky-boot.js — 天色与玻璃折射的首帧脚本（SPA 壳、落地页、详情页、404 共用一份）。
   必须是 <body> 里的第一段：此时 <head> 的主题包和自定义 CSS 已经就位，还没画第一帧。
   装了主题包、或自定义 CSS 改了 --bg 时整套让位（见 theme-sky.css 文件头）。 */
(function () {
  var KEY = 'skin_sky', SKIES = ['day', 'dusk', 'rain', 'night'];
  var root = document.documentElement;
  var custom = document.getElementById('skin-custom-css');
  var locked = !!document.querySelector('link[rel="stylesheet"][href^="/theme-assets/"]') ||
    !!(custom && /--bg\s*:/.test(custom.textContent));
  var choice = 'auto';
  try { var saved = localStorage.getItem(KEY); if (SKIES.indexOf(saved) >= 0) choice = saved; } catch (e) { /* 隐私模式 */ }

  /* 站点不知道访客那里的天气，所以自动只看钟点；雨天要自己选。 */
  function byClock(d) {
    var h = d.getHours() + d.getMinutes() / 60;
    return h >= 6 && h < 16.5 ? 'day' : h >= 16.5 && h < 19 ? 'dusk' : 'night';
  }
  function mark() {
    var list = document.querySelectorAll('[data-sky-set]');
    for (var i = 0; i < list.length; i++) {
      list[i].setAttribute('aria-pressed', list[i].getAttribute('data-sky-set') === choice ? 'true' : 'false');
    }
  }
  function paint() {
    if (locked) return;
    root.setAttribute('data-sky', choice === 'auto' ? byClock(new Date()) : choice);
    var meta = document.querySelector('meta[name="theme-color"]');
    var bg = getComputedStyle(root).getPropertyValue('--bg').trim();
    if (meta && bg) meta.setAttribute('content', bg);
  }
  function set(next) {
    choice = SKIES.indexOf(next) >= 0 ? next : 'auto';
    try { if (choice === 'auto') localStorage.removeItem(KEY); else localStorage.setItem(KEY, choice); } catch (e) { /* 本次有效 */ }
    paint();
    mark();
    window.dispatchEvent(new CustomEvent('skin:sky', { detail: { choice: choice, sky: root.getAttribute('data-sky') || '' } }));
  }

  /* ── 边缘折射：桌面 Chromium 的渐进增强 ──
     其它浏览器、触屏、窄屏、减少动态、降低透明度、低配机器都只看到普通磨砂玻璃。
     位移图按元素实际尺寸画一次，尺寸不变就不重画。 */
  var many = function (q) { return !!(window.matchMedia && matchMedia(q).matches); };
  var canBend = !locked && !!window.chrome && !!(window.CSS && CSS.supports && CSS.supports('backdrop-filter', 'url(#a)')) &&
    many('(min-width: 761px) and (hover: hover) and (pointer: fine)') &&
    !many('(prefers-reduced-motion: reduce)') && !many('(prefers-reduced-transparency: reduce)') && !many('(prefers-contrast: more)') &&
    (navigator.hardwareConcurrency || 8) > 4 && (navigator.deviceMemory || 8) >= 4;
  var box = null, serial = 0;
  function bend(el, radius, band, amp) {
    if (!canBend || !el) return function () {};
    var id = 'skin-lens-' + (++serial), w = 0, h = 0, raf = 0;
    function draw() {
      raf = 0;
      var nw = Math.round(el.offsetWidth), nh = Math.round(el.offsetHeight);
      if (!nw || !nh || (nw === w && nh === h)) return;
      w = nw; h = nh;
      var c = document.createElement('canvas'); c.width = w; c.height = h;
      var ctx = c.getContext('2d'), img = ctx.createImageData(w, h), a = img.data;
      for (var j = 0; j < h; j++) for (var i = 0; i < w; i++) {
        var px = i + 0.5 - w / 2, py = j + 0.5 - h / 2;
        var qx = Math.abs(px) - w / 2 + radius, qy = Math.abs(py) - h / 2 + radius;
        var m = Math.sqrt(Math.pow(Math.max(qx, 0), 2) + Math.pow(Math.max(qy, 0), 2));
        var dist = radius - m - Math.min(Math.max(qx, qy), 0), k = (j * w + i) * 4, vx = 0, vy = 0;
        if (dist < band) {
          var t = 1 - Math.max(0, dist) / band, g = 1 - Math.sqrt(1 - t * t * 0.98);
          if (qx > 0 && qy > 0) { vx = qx / m; vy = qy / m; } else if (qx > qy) vx = 1; else vy = 1;
          vx *= -(px < 0 ? -1 : 1) * g; vy *= -(py < 0 ? -1 : 1) * g;
        }
        a[k] = 128 + 127 * vx; a[k + 1] = 128 + 127 * vy; a[k + 2] = 128; a[k + 3] = 255;
      }
      ctx.putImageData(img, 0, 0);
      if (!box) {
        box = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
        box.setAttribute('width', '0'); box.setAttribute('height', '0'); box.setAttribute('aria-hidden', 'true');
        box.style.position = 'absolute';
        document.body.appendChild(box);
      }
      var old = document.getElementById(id); if (old) old.remove();
      box.insertAdjacentHTML('beforeend', '<filter id="' + id + '" x="0" y="0" width="' + w + '" height="' + h +
        '" filterUnits="userSpaceOnUse" primitiveUnits="userSpaceOnUse" color-interpolation-filters="sRGB"><feImage href="' + c.toDataURL() +
        '" x="0" y="0" width="' + w + '" height="' + h + '" result="m"/><feDisplacementMap in="SourceGraphic" in2="m" scale="' + amp * 2 +
        '" xChannelSelector="R" yChannelSelector="G"/></filter>');
      el.style.setProperty('--lens', 'url(#' + id + ')');
    }
    var ro = new ResizeObserver(function () { if (!raf) raf = requestAnimationFrame(draw); });
    ro.observe(el);
    return function () { ro.disconnect(); if (raf) cancelAnimationFrame(raf); var f = document.getElementById(id); if (f) f.remove(); };
  }

  window.__skinSky = {
    locked: locked,
    choice: function () { return choice; },
    set: set,
    byClock: byClock,
    bend: bend
  };
  paint();
  /* 服务端页面没有框架：选天色的按钮和要折射的玻璃都用属性声明。 */
  document.addEventListener('click', function (e) {
    var b = e.target && e.target.closest ? e.target.closest('[data-sky-set]') : null;
    if (b) set(b.getAttribute('data-sky-set'));
  });
  /* load 不冒泡，用捕获接。老站的 22×17 披风没有补成 64×32，裁切要按另一个比例。 */
  document.addEventListener('load', function (e) {
    var im = e.target;
    if (im && im.tagName === 'IMG' && im.closest('.fig.flat')) im.classList.toggle('short', im.naturalWidth < im.naturalHeight * 1.6);
  }, true);
  document.addEventListener('DOMContentLoaded', function () {
    mark();
    var glass = document.querySelectorAll('[data-lens]');
    for (var i = 0; i < glass.length; i++) bend(glass[i], 16, 14, 16);
  });
})();
