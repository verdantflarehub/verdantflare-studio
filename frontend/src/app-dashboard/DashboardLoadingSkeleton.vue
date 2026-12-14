<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  title?: string
}>()

const headingTitle = computed(() => props.title?.trim() || '应用控制台')
const ariaLabel = computed(() => `正在加载 ${headingTitle.value}`)

const galleryWidths = [
  ['82%', '94%', '64%'],
  ['76%', '90%', '58%'],
  ['86%', '92%', '62%'],
  ['74%', '88%', '60%'],
  ['80%', '95%', '66%'],
  ['78%', '86%', '54%'],
] as const

const tableRows = [
  ['22%', '44%', '16%', '12%'],
  ['18%', '50%', '14%', '12%'],
  ['24%', '42%', '16%', '12%'],
] as const
</script>

<template>
  <section class="skeleton-stage" aria-busy="true" :aria-label="ariaLabel">
    <div class="skel-surface skel-header-surface">
      <div class="skel-header-row">
        <div class="skel-header-main">
          <h1 class="skel-heading-title">{{ headingTitle }}</h1>
          <div class="skel-bar soft" style="width: 360px; max-width: 72vw; height: 13px" aria-hidden="true" />
        </div>
        <div class="skel-bar soft" style="width: 210px; height: 24px; border-radius: 999px" aria-hidden="true" />
      </div>
    </div>

    <div class="skel-tabs-row" aria-hidden="true">
      <div class="skel-tabs-left">
        <div class="skel-bar" style="width: 42px; height: 16px" />
        <div class="skel-bar soft" style="width: 42px; height: 16px" />
        <div class="skel-bar soft" style="width: 42px; height: 16px" />
      </div>
      <div class="skel-tabs-right">
        <div class="skel-bar soft" style="width: 210px; height: 30px; border-radius: 8px" />
        <div class="skel-bar soft" style="width: 110px; height: 30px; border-radius: 8px" />
        <div class="skel-bar soft" style="width: 88px; height: 30px; border-radius: 8px" />
      </div>
    </div>

    <div class="skel-chips-row" aria-hidden="true">
      <div class="skel-bar" style="width: 72px; height: 26px; border-radius: 999px" />
      <div class="skel-bar soft" style="width: 82px; height: 26px; border-radius: 999px" />
      <div class="skel-bar soft" style="width: 76px; height: 26px; border-radius: 999px" />
      <div class="skel-bar soft" style="width: 76px; height: 26px; border-radius: 999px" />
    </div>

    <div class="skel-gallery-grid" aria-hidden="true">
      <div v-for="(widths, idx) in galleryWidths" :key="idx" class="skel-task-card">
        <div class="skel-bar skel-thumb" />
        <div class="skel-card-body">
          <div class="skel-bar" :style="{ width: widths[0], height: '13px' }" />
          <div class="skel-bar soft" :style="{ width: widths[1], height: '11px' }" />
          <div class="skel-bar soft" :style="{ width: widths[2], height: '11px' }" />
        </div>
      </div>
    </div>

    <div class="skel-surface skel-table-surface" aria-hidden="true">
      <div v-for="(cols, rIdx) in tableRows" :key="rIdx" class="skel-table-row">
        <div class="skel-bar" :style="{ width: cols[0], height: '12px' }" />
        <div class="skel-bar soft" :style="{ width: cols[1], height: '12px' }" />
        <div class="skel-bar soft" :style="{ width: cols[2], height: '12px' }" />
        <div class="skel-bar soft" :style="{ width: cols[3], height: '22px', borderRadius: '6px' }" />
      </div>
    </div>
  </section>
</template>

<style scoped>
.skeleton-stage {
  --skel-base: rgba(21, 35, 30, 0.08);
  --skel-soft: rgba(21, 35, 30, 0.045);
  --vf-shimmer-105: linear-gradient(
    105deg,
    transparent 18%,
    rgba(8, 126, 96, 0.10) 44%,
    rgba(255, 255, 255, 0.68) 52%,
    rgba(8, 126, 96, 0.08) 60%,
    transparent 82%
  );
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
  width: 100%;
  animation: fadeReveal 180ms var(--vf-ease-out, cubic-bezier(0.22, 1, 0.36, 1));
}

:global(body[data-theme="dark"]) .skeleton-stage {
  --skel-base: rgba(236, 241, 234, 0.10);
  --skel-soft: rgba(236, 241, 234, 0.055);
  --vf-shimmer-105: linear-gradient(
    105deg,
    transparent 18%,
    rgba(117, 199, 171, 0.14) 45%,
    rgba(236, 241, 234, 0.20) 52%,
    rgba(117, 199, 171, 0.12) 60%,
    transparent 82%
  );
}

@keyframes fadeReveal {
  from { opacity: 0; transform: translateY(2px); }
  to { opacity: 1; transform: translateY(0); }
}

.skel-surface {
  background: var(--card, var(--panel));
  border: 0.5px solid var(--line);
  border-radius: 10px;
  box-shadow: var(--vf-shadow-card);
  padding: 14px 18px;
}

.skel-header-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
}

.skel-header-main {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}

.skel-heading-title {
  font-size: 20px;
  font-weight: 680;
  letter-spacing: -0.02em;
  line-height: 1.25;
  color: var(--ink);
  margin: 0;
}

.skel-bar {
  position: relative;
  overflow: hidden;
  border-radius: 6px;
  background: var(--skel-base);
}

.skel-bar.soft {
  background: var(--skel-soft);
}

.skel-bar::after {
  content: "";
  position: absolute;
  inset: 0;
  background: var(--vf-shimmer-105);
  transform: translateX(-100%);
  animation: shimmerSweep 1.85s cubic-bezier(0.4, 0, 0.2, 1) infinite;
}

@keyframes shimmerSweep {
  100% { transform: translateX(100%); }
}

.skel-tabs-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding-bottom: 10px;
  border-bottom: 0.5px solid var(--line-strong);
  flex-wrap: wrap;
}

.skel-tabs-left {
  display: flex;
  gap: 22px;
}

.skel-tabs-right {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.skel-chips-row {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.skel-gallery-grid {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 10px;
}

@media (max-width: 1600px) {
  .skel-gallery-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

@media (max-width: 860px) {
  .skel-gallery-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.skel-task-card {
  background: var(--card, var(--panel));
  border: 0.5px solid var(--line);
  border-radius: 10px;
  box-shadow: var(--vf-shadow-card);
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.skel-thumb {
  width: 100%;
  aspect-ratio: 16 / 10;
  border-radius: 0;
}

.skel-card-body {
  padding: 9px 10px 10px;
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.skel-table-surface {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.skel-table-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
</style>
