// useGroupPhoto.js — 三个位置上站着谁。默认一个人都没有。
//
// 移走和清空都能撤回；撤回还原的是整排站位，所以之后只要又请了人、换了人，就把它收起，
// 不会把后来的人冲掉。不碰 DOM 和 i18n，node 里就能测。
import { computed, ref } from 'vue'
import { SEATS } from '../photo/stage.js'

export const POSES = ['stand', 'wave', 'cheer']
export const TURNS = { left: -0.45, front: 0, right: 0.45, back: Math.PI - 0.4 }
const ENTRANCE = ['right', 'front', 'left'] // 左边的人朝右，右边的人朝左，都看向中间

export function useGroupPhoto() {
  const seats = ref(Array(SEATS).fill(null))
  const undo = ref(null) // { seats, name }；清空时 name 为空
  const people = computed(() => seats.value.filter(Boolean).length)
  const free = computed(() => seats.value.findIndex((s) => !s))

  const at = (i, v) => { seats.value = seats.value.map((s, k) => (k === i ? v : s)) }

  // 位置上有人就换皮肤，动作和朝向留着；没人就请他站过来。
  function put(i, who) {
    if (!(i >= 0 && i < SEATS)) return
    const now = seats.value[i]
    undo.value = null
    at(i, { pose: now ? now.pose : 'stand', turn: now ? now.turn : ENTRANCE[i], ...who })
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
    if (!people.value) return
    undo.value = { seats: seats.value, name: '' }
    seats.value = Array(SEATS).fill(null)
  }
  function takeBack() {
    if (!undo.value) return
    seats.value = undo.value.seats
    undo.value = null
  }

  return { seats, undo, people, free, put, move, remove, clear, takeBack }
}
