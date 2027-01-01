// useGroupPhoto.js — 几个位置上站着谁。默认一个人都没有。
//
// room 是当前场景的站位数。换到站位更少的场景时，后面的人先补进前面的空位；还站不下的
// 留在 waiting 里，不进画面也不算人数，换回大场景就回来。
//
// 移走和清空都能撤回；撤回还原的是整排站位，所以之后只要又请了人、换了人，就把它收起，
// 不会把后来的人冲掉。不碰 DOM 和 i18n，node 里就能测。
import { computed, ref, watch } from 'vue'
import { SEATS } from '../photo/stage.js'

export const POSES = ['stand', 'wave', 'cheer']
export const TURNS = { left: -0.45, front: 0, right: 0.45, back: Math.PI - 0.4 }
// 左边的人朝右，右边的人朝左，都看向中间
const ENTRANCE = { 1: ['front'], 2: ['right', 'left'], 3: ['right', 'front', 'left'] }

export function useGroupPhoto(room = ref(SEATS)) {
  const seats = ref(Array(SEATS).fill(null))
  const undo = ref(null) // { seats, name }；清空时 name 为空
  const row = computed(() => seats.value.slice(0, room.value))
  const waiting = computed(() => seats.value.slice(room.value).filter(Boolean))
  const people = computed(() => row.value.filter(Boolean).length)
  const free = computed(() => row.value.findIndex((s) => !s))

  const at = (i, v) => { seats.value = seats.value.map((s, k) => (k === i ? v : s)) }

  function settle() {
    const next = [...seats.value]
    for (let i = room.value; i < next.length; i++) {
      const gap = next.findIndex((s, k) => k < room.value && !s)
      if (gap < 0 || !next[i]) continue
      next[gap] = next[i]
      next[i] = null
    }
    seats.value = next
  }
  watch(room, settle, { flush: 'sync' })

  // 位置上有人就换皮肤，动作和朝向留着；没人就请他站过来。
  function put(i, who) {
    if (!(i >= 0 && i < room.value)) return
    const now = seats.value[i]
    undo.value = null
    at(i, { pose: now ? now.pose : 'stand', turn: now ? now.turn : ENTRANCE[room.value][i], ...who })
  }
  function move(i, change) {
    if (!seats.value[i]) return
    undo.value = null
    at(i, { ...seats.value[i], ...change })
  }
  function remove(i) {
    const who = seats.value[i]
    if (!who) return
    undo.value = { seats: seats.value, name: who.name }
    at(i, null)
  }
  function clear() {
    if (!seats.value.some(Boolean)) return
    undo.value = { seats: seats.value, name: '' }
    seats.value = Array(SEATS).fill(null)
  }
  function takeBack() {
    if (!undo.value) return
    seats.value = undo.value.seats
    undo.value = null
    settle() // 移走之后可能换过场景
  }

  return { row, waiting, undo, people, free, put, move, remove, clear, takeBack }
}
