<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import type { AppContext } from './types'
import { creationGallery, type SharedOutput } from '../platform/creation-gallery'

const dialog = ref<HTMLDialogElement>()
const items = ref<SharedOutput[]>([])
const note = ref(''), failed = ref(false), loading = ref(false)
const medium = ref(''), path = ref('')
let client: ReturnType<typeof creationGallery> | undefined
let request: AbortController | undefined

function clear() {
  request?.abort()
  client = undefined
  items.value = []
  failed.value = false
  dialog.value?.close()
}
async function read(retry = false) {
  if (!client) return
  request?.abort()
  const { signal } = request = new AbortController()
  loading.value = true
  note.value = '正在核对成品…'
  try {
    const api = client
    if (retry) await api.retry(signal)
    const data = await api.list(signal)
    if (signal.aborted) return
    items.value = data.items
    failed.value = data.failed > 0
    note.value = failed.value ? '有成品尚未公开。重试不会重新生成。' :
      data.pending ? '有任务尚未取得成品，稍后可刷新。' : items.value.length ? '仅展示当前组织最近公开的成品' : '暂无公开成品'
  } catch { if (!signal.aborted) note.value = '暂时无法读取，请刷新重试。' }
  finally { if (!signal.aborted) loading.value = false }
}
function open(context: AppContext) {
  client = creationGallery(context)
  path.value = client.path
  medium.value = client.medium
  dialog.value?.showModal()
  void read()
}
defineExpose({open, clear})
onBeforeUnmount(clear)
</script>

<template>
  <dialog ref="dialog" class="org-gallery" aria-label="组织公开" @close="clear">
    <header>
      <strong>组织公开</strong>
      <button v-if="failed" :disabled="loading" @click="read(true)">重试公开</button>
      <button :disabled="loading" @click="read()">刷新</button>
      <button @click="clear">关闭</button>
    </header>
    <p role="status">{{ note }}</p>
    <section>
      <figure v-for="item in items" :key="item.id + item.index">
        <img v-if="medium === 'image'" loading="lazy" :src="path+'/'+item.id+'/'+item.index" alt="公开图片">
        <video v-else-if="medium === 'video'" controls preload="none" :src="path+'/'+item.id+'/'+item.index"></video>
        <audio v-else controls preload="none" :src="path+'/'+item.id+'/'+item.index"></audio>
        <figcaption>{{ new Date(item.created).toLocaleString() }} · #{{ item.index+1 }}</figcaption>
      </figure>
    </section>
  </dialog>
</template>

<style scoped>
.org-gallery {position:fixed;inset:0;margin:auto;width:min(1000px,94vw);max-height:85dvh;overflow:auto;background:var(--panel,#171b19);color:var(--ink,#ecf4ee);padding:20px;border:1px solid #838d8660;border-radius:14px}
.org-gallery::backdrop {background:#040c0999;backdrop-filter:blur(6px)}
header {display:flex;align-items:center;gap:8px;flex-wrap:wrap}
strong {margin-right:auto}
button {background:transparent;font-size:13px;color:inherit;padding:6px 12px;border:1px solid #838d8660;border-radius:7px;cursor:pointer}
button:hover {border-color:#70ceaf}
section {display:grid;grid-template-columns:repeat(auto-fill,minmax(min(100%,275px),1fr));gap:16px}
figure {margin:0;min-width:0}
img,video,audio {width:100%;display:block;border-radius:8px}
img,video {aspect-ratio:16/10;object-fit:contain;background:#0b100f}
p,figcaption {font-size:12px;opacity:.8;margin:12px 0}
</style>
