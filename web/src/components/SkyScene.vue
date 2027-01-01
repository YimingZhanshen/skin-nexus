<script setup>
// SkyScene.vue — 天、远山、地面。样式在 server/cmd/skin-nexus/shell.css（落地页和
// 详情页画的是同一张景），这里只出 SVG 轮廓。父元素要自己 position: relative。
import { LAYERS } from './skyLayers.js'
</script>

<template>
  <div class="sky-scene" aria-hidden="true">
    <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1440 320" preserveAspectRatio="none">
      <path v-for="l in LAYERS" :key="l.name" :class="l.name" :d="l.d" />
    </svg>
  </div>
</template>
