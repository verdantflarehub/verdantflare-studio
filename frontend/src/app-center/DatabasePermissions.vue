<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { readAccess, repairAccess, type DatabaseAccess } from './database-access'

defineEmits<{ back: [] }>()
const rows = ref<DatabaseAccess[]>([])
const query = ref('')
const pending = ref('')
const notice = ref('')
const shown = computed(() => rows.value.filter(row => row.installed &&
  (row.appId + ' 数据库读写 ' + row.purpose).toLowerCase().includes(query.value.trim().toLowerCase())))
async function refresh(appId = '') {
  if (pending.value) return
  pending.value = appId || '*'
  notice.value = ''
  try {
    if (appId) await repairAccess(appId)
    rows.value = await readAccess()
    if (appId) notice.value = appId + ' 数据库读写已验证'
  } catch (e) {
    notice.value = e instanceof Error ? e.message : '应用权限操作失败'
  } finally {
    pending.value = ''
  }
}
onMounted(() => refresh())
</script>

<template>
  <main class="main appcenter-page"><div class="workspace">
    <header class="heading">
      <div class="heading-left"><h1>应用权限</h1><p>应用只能读写自己的数据库空间。删除应用成功后自动撤销权限。</p></div>
      <button class="btn ghost" @click="$emit('back')">返回应用中心</button>
    </header>
    <div class="grant-tools">
      <input v-model="query" type="search" aria-label="按应用或权限筛选" placeholder="搜索应用或权限">
      <button class="btn" :disabled="!!pending" @click="refresh()">刷新</button>
    </div>
    <p role="status">{{ pending ? '正在核对权限…' : notice }}</p>
    <p v-if="!pending && !notice && !shown.length">没有符合条件的应用</p>
    <article v-for="row in shown" :key="row.appId" class="grant-row">
      <div><strong>{{ row.appId }}</strong><p>数据库读写 · 仅限本应用空间 · {{ row.purpose }}</p></div>
      <span>{{ row.granted ? '已授权' : '未授权' }}</span>
      <button class="btn" :disabled="!!pending" @click="refresh(row.appId)">{{ row.granted ? '修复权限' : '补授权' }}</button>
    </article>
  </div></main>
</template>

<style scoped>
.grant-tools, .grant-row { display:flex; align-items:center; flex-wrap:wrap; gap:16px; padding:16px 0; }
.grant-row { border-bottom: 1px solid var(--line, #8884); }
.grant-row div { flex:1; min-width:200px; }
.grant-row p { color:var(--muted); margin:6px 0 0; }
input { color:inherit; background:transparent; border:1px solid var(--line, #8886); border-radius:8px; padding:9px 12px; }
</style>
