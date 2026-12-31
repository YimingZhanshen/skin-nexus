// useWardrobe.js — 更衣间和衣柜共用的一件事：把一件衣服穿到一个角色身上。
//
// 点一下就先换上（页面不等网络），服务端没答应就换回原来那身并说明原因。规则：
//   · 同一时刻只有一次保存在路上，连点不会把两次请求的先后顺序打乱；
//   · 失败后重新读一次角色：超时不等于没存上，以服务端说的为准。读完之前不放行下一次
//     保存；读到的正是要穿的那件，就按成功算；
//   · 「换回来」只在身上还是它记的那件时有效，对不上就收起，不会跳回更早的一身；
//   · 「换回来」走的是同一条保存路径，撤回失败同样会回滚。
// 不碰 DOM，不碰 i18n，api 由调用方传入，node 里就能测完整套行为。
import { computed, ref } from 'vue'

const KINDS = {
  skin: { tid: 'SkinTID', url: 'SkinURL', hash: 'SkinHash', preview: 'SkinPreviewURL' },
  cape: { tid: 'CapeTID', url: 'CapeURL', hash: 'CapeHash' },
}

export function wornTid(player, kind) {
  return Number((player && player[KINDS[kind].tid]) || 0)
}

// 换装只覆盖这一个槽位的字段，另一个槽位和角色本身的资料原样保留。
function dressed(player, kind, item) {
  const k = KINDS[kind]
  const next = { ...player, [k.tid]: item ? Number(item.id) : 0, [k.url]: item ? item.url || '' : '', [k.hash]: item ? item.hash || '' : '' }
  if (kind === 'skin') {
    next[k.preview] = item ? item.previewURL || '' : ''
    next.SkinModel = item && item.model === 'slim' ? 'slim' : 'default'
  }
  return next
}

export function useWardrobe({ api, onSessionLoss = () => false, remember = () => {}, recall = () => 0 }) {
  const players = ref([])
  const ready = ref(false)
  const playerId = ref(0)
  const saving = ref(0) // 正在保存的材质 id；脱下时是 -1
  const failure = ref(null) // { kind, reason }
  const undo = ref(null) // { pid, kind, before, after, label }；after 是换上的那件的 id
  const loadError = ref('')
  let seq = 0
  // 保存报错、重读也失败的槽位：屏幕上那件只是猜的，不能当「上一身」记下来。
  // 读到一次角色，或这个槽位存上一次，就又有准数了。
  const unsure = new Set()
  const slot = (pid, kind) => pid + ':' + kind

  const find = (pid) => players.value.find((p) => p.ID === pid)
  const player = computed(() => find(playerId.value) || null)

  // 返回这次读到的内容是否生效（读失败，或被更新的一次读取、换装顶掉，都算没有）。
  async function load() {
    const mine = ++seq
    try {
      const d = await api.players()
      if (mine !== seq) return false
      players.value = d.players || []
      unsure.clear()
      const u = undo.value
      if (u && wornTid(find(u.pid), u.kind) !== u.after) undo.value = null
      loadError.value = ''
      ready.value = true
      if (!player.value) {
        const last = Number(recall()) || 0
        const pick = players.value.find((p) => p.ID === last) || players.value[0]
        playerId.value = pick ? pick.ID : 0
      }
      return true
    } catch (e) {
      if (mine === seq && !onSessionLoss(e)) loadError.value = e.message
      return false
    }
  }

  function choose(pid) {
    if (!players.value.some((p) => p.ID === pid)) return
    playerId.value = pid
    failure.value = null
    remember(pid)
  }

  function replace(pid, next) {
    players.value = players.value.map((p) => (p.ID === pid ? next : p))
  }

  async function put(pid, kind, item) {
    if (saving.value) return false
    const before = find(pid)
    if (!before) return false
    const tid = item ? Number(item.id) : 0
    if (wornTid(before, kind) === tid && !unsure.has(slot(pid, kind))) return false
    seq++ // 正在路上的旧列表不许盖掉这次换装
    failure.value = null
    saving.value = tid || -1
    replace(pid, dressed(before, kind, item))
    try {
      await (kind === 'cape' ? api.setCape(pid, tid) : api.setSkin(pid, tid))
      unsure.delete(slot(pid, kind))
      return before
    } catch (e) {
      replace(pid, before)
      if (onSessionLoss(e)) return false
      const known = await load()
      if (known && find(pid) && wornTid(find(pid), kind) === tid) return before
      if (!known) {
        unsure.add(slot(pid, kind))
        undo.value = null // 不知道身上到底是哪件，也就没有可靠的上一步
      }
      failure.value = { kind, reason: e.message }
      return false
    } finally {
      saving.value = 0
    }
  }

  // 穿上一件；item 为 null 就是脱下。返回是否真的保存了。
  async function wear(kind, item) {
    const pid = playerId.value
    const guessed = unsure.has(slot(pid, kind))
    const before = await put(pid, kind, item)
    if (!before) return false
    undo.value = guessed ? null : { pid, kind, before, after: item ? Number(item.id) : 0, label: item ? item.label || '' : '' }
    if (playerId.value === pid) remember(pid) // 保存途中换了角色，以后选的那个为准
    return true
  }

  async function takeBack() {
    const u = undo.value
    if (!u) return false
    const k = KINDS[u.kind]
    const tid = wornTid(u.before, u.kind)
    const item = tid
      ? { id: tid, url: u.before[k.url], hash: u.before[k.hash], previewURL: u.before.SkinPreviewURL, model: u.before.SkinModel }
      : null
    if (!(await put(u.pid, u.kind, item))) return false
    if (undo.value === u) undo.value = null
    return true
  }

  function dismiss() {
    undo.value = null
    failure.value = null
  }

  return { players, ready, player, playerId, saving, failure, undo, loadError, load, choose, wear, takeBack, dismiss }
}

// 上次选的角色。落地页也要读它（登录后首屏先画这个角色），所以放 cookie 而不是
// localStorage；里面只有一个角色编号，服务端会核对它是不是本人的。
const COOKIE = 'skin_role'
export function rememberRole(pid) {
  document.cookie = `${COOKIE}=${Number(pid) || 0}; path=/; max-age=31536000; samesite=lax`
}
export function recallRole() {
  const m = new RegExp(`(?:^|; )${COOKIE}=(\\d+)`).exec(document.cookie || '')
  return m ? Number(m[1]) : 0
}
