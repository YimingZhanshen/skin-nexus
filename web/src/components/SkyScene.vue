<script setup>
// SkyScene.vue — 天、远山、地面。样式在 server/cmd/skin-nexus/shell.css（落地页和
// 详情页画的是同一张景），这里只出 SVG 轮廓。父元素要自己 position: relative。
const LAYERS = [
  { name: 'mtn-far', d: 'M0,200 L100,162 220,190 340,128 470,172 600,118 730,164 860,108 990,158 1120,124 1260,168 1360,138 1440,162 V320 H0 Z' },
  { name: 'mtn-mid', d: 'M0,240 L140,206 300,236 440,190 580,230 720,186 880,226 1030,196 1180,236 1320,200 1440,226 V320 H0 Z' },
  { name: 'mtn-near', d: 'M0,280 L160,256 330,276 520,250 700,272 900,248 1090,270 1280,250 1440,268 V320 H0 Z' },
]
</script>

<template>
  <div class="sky-scene" aria-hidden="true">
    <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1440 320" preserveAspectRatio="none">
      <path v-for="l in LAYERS" :key="l.name" :class="l.name" :d="l.d" />
    </svg>
  </div>
</template>
