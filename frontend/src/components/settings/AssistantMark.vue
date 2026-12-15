<script setup lang="ts">
import { useId } from 'vue'
import type { Assistant } from '../../platform/clientSetup'
defineProps<{ app: Assistant }>()
const gradient = useId()
</script>
<template>
  <span class="mark" :class="app" aria-hidden="true">
    <svg viewBox="0 0 48 48">
      <g
        v-if="app === 'codex'"
        fill="none"
        stroke="white"
        stroke-width="3.3"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path d="M12 39C0 35 1 19 11 16 13 3 34 1 38 16c12 2 13 22 0 24H12Z" />
        <path d="m14 20 6 6-6 6m11 0h9" />
      </g>
      <g v-else-if="app === 'claude'">
        <path
          v-for="i in 13"
          :key="i"
          fill="#fff9ed"
          :transform="'rotate(' + (i * 360) / 13 + ' 24 24)'"
          :d="'M22 25 21 ' + (4 + (i % 4)) + 'l4 -1 1 22Z'"
        />
      </g>
      <g v-else-if="app === 'workbuddy'">
        <path d="M7 16q-1-5 5-6l17 2q5 .5 5 6l-1 12-10 5-13-3Z" fill="#b6fbff" />
        <path d="M12 21q0-4 5-5l19-3q6-1 6 5l-2 15q0 4-5 5l-14 1-8-5Z" fill="white" />
        <path
          d="m20 24 3 7 4-7 4 6 4-9"
          stroke="#4162ef"
          stroke-width="3.4"
          fill="none"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
      </g>
      <g v-else-if="app === 'antigravity'">
        <defs>
          <linearGradient :id="gradient">
            <stop stop-color="#ec4b3e" />
            <stop offset=".21" stop-color="#ffae21" />
            <stop offset=".38" stop-color="#32b883" />
            <stop offset=".7" stop-color="#3e84ef" />
            <stop offset="1" stop-color="#8a58eb" />
          </linearGradient>
        </defs>
        <path
          d="M6 36C17 35 16 10 24 10s7 25 18 26"
          fill="none"
          :stroke="'url(#' + gradient + ')'"
          stroke-width="6.5"
          stroke-linecap="round"
        />
      </g>
      <path
        v-else
        d="M17 14 7 24l10 10m14-20 10 10-10 10M27 9l-6 30"
        fill="none"
        stroke="currentColor"
        stroke-width="3"
      />
    </svg>
  </span>
</template>
<style scoped>
.mark {
  display: grid;
  place-items: center;
  width: 42px;
  aspect-ratio: 1;
  border-radius: 27%;
  flex: none;
  box-shadow:
    inset 0 1px 1px #ffffff48,
    inset 0 -3px 5px #1111,
    0 2px 4px #1624310c;
}
svg {
  width: 82%;
}
.codex {
  background:
    radial-gradient(ellipse at 17% -5%, #79daff, transparent 62%),
    linear-gradient(150deg, #459fff, #225de4 69%, #263cb2);
}
.claude {
  background: #d87552;
}
.antigravity {
  background: #fcfcfc;
}
.workbuddy {
  background: linear-gradient(130deg, #2bc3ff, #426aff 50%, #6543f0);
}
</style>
