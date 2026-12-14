<script setup lang="ts">
import { ref, watch, nextTick } from 'vue'
import { useRoute } from 'vue-router'
const modes = { hidden:'全部收起', compact:'仅图标', expanded:'完整侧栏' } as const
type Rail = keyof typeof modes
const mode = ref<Rail>('expanded')
try {
  const saved = localStorage.getItem('studio.sidebar.layout')
  if (saved && Object.hasOwn(modes, saved)) mode.value = saved as Rail
} catch { /* use the default when preferences are unavailable */ }
const trigger = ref<HTMLButtonElement>()
const menu = ref<HTMLElement>()
const route = useRoute()
function dismiss() {
  if (mode.value === 'hidden') document.getElementById('studio-sidebar')?.hidePopover?.()
  menu.value?.hidePopover()
}
watch(() => route.fullPath, dismiss)
function choose(value: Rail) {
  if (mode.value === 'hidden') dismiss()
  mode.value = value
  try { localStorage.setItem('studio.sidebar.layout', value) } catch { /* session only */ }
  menu.value?.hidePopover()
  void nextTick(() => trigger.value?.focus())
}
function move(event: KeyboardEvent) {
  const items = Array.from(menu.value?.querySelectorAll('button') ?? [])
  const i = items.indexOf(document.activeElement as HTMLButtonElement)
  const j = ({ArrowUp:(i+2)%3,ArrowDown:(i+1)%3,Home:0,End:2} as Record<string, number>)[event.key]
  if (j !== undefined) { event.preventDefault(); items[j]?.focus() }
}

import HostSidebar from './components/HostSidebar.vue'
import HostLoginDialog from './components/HostLoginDialog.vue'
import StudioMediaLightbox from './components/StudioMediaLightbox.vue'
</script>

<template>
  <div class="studio-layout" :data-rail="mode">
    <HostSidebar :rail="mode" />
    <button v-if="mode === 'hidden'" class="rail-control peek" popovertarget="studio-sidebar" aria-label="临时打开导航" title="临时打开导航">
      <svg viewBox="0 0 24 24"><path d="M4 6h16M4 12h11M4 18h16"/></svg>
    </button>
    <button ref="trigger" class="rail-control layout" popovertarget="rail-menu" :title="'侧栏布局 · '+modes[mode]" aria-label="侧栏布局" aria-haspopup="menu">
      <svg viewBox="0 0 24 24"><rect x="3" y="5" width="18" height="14" rx="3"/><path v-if="mode !== 'hidden'" :d="mode === 'compact' ? 'M8 5v14' : 'M11 5v14'"/></svg>
    </button>
    <div ref="menu" id="rail-menu" role="menu" aria-label="侧栏布局" popover @keydown="move">
      <button v-for="(label,key) in modes" :key="key" role="menuitemradio" :autofocus="mode === key" :aria-checked="mode === key" @click="choose(key)">
        {{ label }} <span v-if="mode === key">✓</span>
      </button>
    </div>
    <RouterView />
    <HostLoginDialog />
    <StudioMediaLightbox />
    <div id="toast" class="toast" role="status" aria-live="polite"></div>
  </div>
</template>

<style>
.studio-layout { display:grid; grid-template-columns:var(--sidebar-width) minmax(0,1fr); min-height:100dvh; }
.studio-layout > .main { margin-left:0; }
@media(max-width:700px) { .studio-layout { --sidebar-width:64px; } }

.studio-layout[data-rail=compact] { --sidebar-width:64px }
.studio-layout[data-rail=hidden] { grid-template-columns:minmax(0,1fr) }
.studio-layout[data-rail=hidden] .host-sidebar:popover-open { position:fixed; inset:0 auto 0 0; width:248px; height:100dvh; margin:0; overflow:auto; border:0; color:var(--ink); box-shadow:10px 0 36px #0003 }
.rail-control { position:fixed; z-index:40; display:grid; place-items:center; width:32px; height:32px; padding:6px; border-radius:9px; border:1px solid var(--line); color:var(--muted); background:var(--shell-panel); box-shadow:0 2px 10px #0001; cursor:pointer }
.rail-control svg { width:18px; height:18px; fill:none; stroke:currentColor; stroke-width:1.6; stroke-linecap:round }
.rail-control.layout { right:16px; bottom:16px }
.rail-control.peek { left:4px; top:50% }
#rail-menu { position:fixed; inset:auto 16px 54px auto; margin:0; padding:5px; width:148px; background:var(--shell-panel); border:1px solid var(--line); color:var(--ink); border-radius:12px; box-shadow:0 8px 30px #0002 }
#rail-menu button { display:flex; justify-content:space-between; padding:9px 12px; background:none; color:inherit; border:0; border-radius:7px; width:100%; cursor:pointer }
#rail-menu button:hover,#rail-menu button[aria-checked=true] { background:var(--selected) }
body:not([data-theme=dark]) .host-sidebar { --ink:#f5f5f4; --muted:#c5bfb9; --line:#49433f; --line-strong:#645b56; --accent:#8edace; --selected:#ccfbf1; --shell-button:#403a37; color:var(--ink) }
body:not([data-theme=dark]) .host-sidebar .menu-row.current,body:not([data-theme=dark]) .host-sidebar .utility[aria-current=page] { background:var(--selected); color:#0f766e }
.studio-layout[data-rail=compact] .host-sidebar { padding:22px 7px 12px }
.studio-layout[data-rail=compact] :is(.brand,.row-action,.utility) { display:flex; justify-content:center; padding-inline:0 }
.studio-layout[data-rail=compact] :is(.brand-copy,.utility-label,.status-text,.utility>.chevron,.system-hint,.children,.row-toggle,.row-action>:not(.icon-slot)) { display:none }
</style>
