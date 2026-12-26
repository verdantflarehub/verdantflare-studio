<script setup lang="ts">
import type { AppCenterCard, V2CommonAction } from './schema.generated'
import AppIcon from './AppIcon.vue'
import AppNavigationPreferences from '../components/AppNavigationPreferences.vue'
import { actionButtonLabel, actionLabels, displayStatusLabel, factLabel, reasonLabel } from './labels'
import { publisherLabel, observedTime, resourceLabel } from './presentation'
import { computed } from 'vue'
import { forceUpgradeTarget, inFlightLabel, upgradeBlocked } from './force-upgrade'
import { openIntentV2 } from './v2-client'
import { useNavigationStore } from '../platform/navigationStore'

const props = defineProps<{ card: AppCenterCard; stale: boolean; groupLabel: string; submitting?: boolean }>()
const navigation = useNavigationStore()
const hasNavigation = computed(() =>
  props.card.state !== 'not_installed'
  && Boolean(props.card.openBinding)
  && navigation.entries.some(entry => entry.installationId === props.card.openBinding?.installationId && entry.appId === props.card.appId),
)
const emit = defineEmits<{ back: []; action: [card: AppCenterCard, kind: string]; refreshOperation: [] }>()
const blocked = computed(() => upgradeBlocked(props.card, props.stale))
const retryAction = computed(() => props.card.actions.find(action => action.kind === 'upgrade'))
const forceAvailable = computed(() => Boolean(forceUpgradeTarget(props.card, false)))
const rowActions = computed(() => props.card.actions.filter(item => !(blocked.value && item.kind === 'upgrade')))

function actionDisabled(action: V2CommonAction) {
  if (props.submitting || !action.enabled || props.stale) return true
  if (action.kind === 'open') return openIntentV2(props.card, props.stale) === 'unavailable'
  return false
}
function actionTip(action: V2CommonAction) {
  if (props.submitting) return '提交中…'
  if (!actionDisabled(action)) return ''
  if (props.stale) return '当前信息已过期，请刷新'
  if (!action.enabled) return reasonLabel(action.reasonCode)
  if (action.kind === 'open') return reasonLabel(props.card.stateReason ?? 'APPCENTER_OPEN_UNAVAILABLE')
  return ''
}
const bytes = (value: number) => value < 1024 ? `${value} B` : value < 1024 ** 2 ? `${(value / 1024).toFixed(1)} KiB` : value < 1024 ** 3 ? `${(value / 1024 ** 2).toFixed(1)} MiB` : `${(value / 1024 ** 3).toFixed(1)} GiB`
const progressPercent = computed(() => {
  const p = props.card.progress
  if (!p || p.totalBytes === null || p.totalBytes <= 0) return null
  return Math.min(100, Math.round((p.downloadedBytes / p.totalBytes) * 100))
})
const entryStatusLabel = computed(() => {
  const intent = openIntentV2(props.card, props.stale)
  if (intent === 'start') return '已停止（打开时提示启动）'
  if (intent === 'open') {
    if (props.card.state === 'abnormal') return props.card.openBinding ? '异常（可打开查看状态）' : '控制面暂不可达（可打开查看异常）'
    return '可用'
  }
  if (!props.card.openBinding) return '尚无可用入口'
  return '暂不可用'
})
</script>

<template>
  <section class="appcenter-detail" aria-label="应用详情">
    <nav class="detail-breadcrumb" aria-label="面包屑"><button @click="emit('back')">应用中心</button><span>/</span><span aria-current="page">{{ card.display.name }}</span></nav>
    <header class="panel detail-summary">
      <div class="detail-title"><AppIcon :icon-ref="card.display.iconRef" /><div><h2>{{ card.display.name }}</h2><p class="muted">{{ publisherLabel(card.display.publisherId) }} · {{ groupLabel }}</p></div></div>
      <p class="detail-description">{{ card.display.description || '应用说明待补充' }}</p>
      <p class="detail-state">{{ submitting ? '提交中…' : stale ? '信息已过期 · 请刷新' : displayStatusLabel(card.state) }}<span v-if="card.state === 'abnormal' && card.stateMessage"> · {{ card.stateMessage }}</span></p>
      <div class="action-row"><span v-for="action in rowActions" :key="action.kind" class="detail-action" :tabindex="actionTip(action) ? 0 : undefined">
        <button class="btn" :disabled="actionDisabled(action)" @click="emit('action', card, action.kind)">{{ actionButtonLabel(action, Boolean(blocked)) }}</button>
        <span v-if="actionTip(action)" class="action-tip" role="tooltip">{{ actionTip(action) }}</span>
      </span><span v-if="forceAvailable && retryAction && !blocked" class="detail-action" :tabindex="actionTip(retryAction) ? 0 : undefined">
        <button class="btn danger" :disabled="actionDisabled(retryAction)" @click="emit('action', card, 'force_upgrade')">{{ actionLabels.force_upgrade }}</button>
        <span v-if="actionTip(retryAction)" class="action-tip" role="tooltip">{{ actionTip(retryAction) }}</span>
      </span></div>
    </header>
    <slot />
    <div class="detail-columns">
      <section class="panel detail-section"><h3>安装与运行</h3><dl>
        <dt>应用标识</dt><dd>{{ card.appId }}</dd>
        <dt>安装版本</dt><dd>{{ card.installedVersion ?? '未安装' }}</dd>
        <dt>目录候选版本</dt><dd>{{ card.candidateVersion ?? '暂无可信候选' }}</dd>
        <dt>当前状态</dt><dd>{{ displayStatusLabel(card.state) }}<small v-if="card.stateReason">{{ reasonLabel(card.stateReason) }}</small></dd>
        <dt>期望状态</dt><dd>{{ card.desiredState ? factLabel(card.desiredState) : '无安装记录' }}</dd>
        <template v-if="card.openBinding"><dt>安装标识</dt><dd>{{ card.openBinding.installationId }}</dd></template>
        <dt>应用分组</dt><dd>{{ groupLabel }}</dd>
        <template v-if="card.display.disabledReason"><dt>未开放原因</dt><dd>{{ card.display.disabledReason }}</dd></template>
      </dl></section>
      <section class="panel detail-section"><h3>应用入口</h3><dl>
        <dt>入口状态</dt><dd>{{ entryStatusLabel }}</dd>
        <template v-if="card.openBinding"><dt>承载方式</dt><dd>应用 Dashboard</dd>
          <dt>绑定版本</dt><dd>{{ card.openBinding.appVersion }}</dd></template>
      </dl><p class="muted detail-note">打开或关闭页面与后端实例运行独立。</p></section>
      <section class="panel detail-section"><h3>声明模型</h3><ul v-if="card.display.models?.length" class="detail-tags"><li v-for="model in card.display.models" :key="model">{{ model }}</li></ul><p v-else class="muted">{{ card.display.models ? '未声明模型' : '模型资料待补充' }}</p><p class="muted detail-note">模型名称来自应用资料，下载与运行状态请在应用内查看。</p></section>
      <section class="panel detail-section"><h3>声明能力</h3><ul v-if="card.display.capabilities?.length" class="detail-tags"><li v-for="capability in card.display.capabilities" :key="capability">{{ capability }}</li></ul><p v-else class="muted">{{ card.display.capabilities ? '未声明能力' : '能力资料待补充' }}</p><p class="muted detail-note">实际可用能力取决于服务状态与当前权限。</p></section>
      <section class="panel detail-section"><h3>管理服务声明资源</h3><dl v-if="card.display.resourceTags.length"><template v-for="tag in card.display.resourceTags" :key="tag.kind"><dt>{{ resourceLabel(tag.kind) }}</dt><dd>{{ tag.value }} {{ tag.unit }}</dd></template></dl><p v-else class="muted">未提供资源声明</p><p class="muted detail-note">实例的计算需求与实际占用由应用展示。</p></section>
      <section class="panel detail-section"><h3>最近操作</h3>
        <section v-if="blocked" class="op-blocked" aria-label="升级被在途任务阻止">
          <p class="op-warn">升级到 v{{ blocked.appVersion }} 被在途任务阻止</p>
          <dl><dt>失败时间</dt><dd>{{ observedTime(blocked.failedAt) }}</dd><dt>原因码</dt><dd><code>INSTALLATION_BUSY</code></dd>
            <dt>在途记录</dt><dd>{{ inFlightLabel(blocked.inFlight) }}</dd><dt>操作编号</dt><dd>{{ blocked.forceBasisOperationId }}</dd></dl>
          <p class="muted">可等待任务完成后重试升级；强制升级可能中断正在执行的任务。</p>
          <div class="op-actions">
            <button v-if="retryAction" class="btn" :disabled="actionDisabled(retryAction)" :title="actionTip(retryAction)" @click="emit('action', card, 'upgrade')">重试升级</button>
            <button v-if="forceAvailable && retryAction" class="btn danger" :disabled="actionDisabled(retryAction)" :title="actionTip(retryAction)" @click="emit('action', card, 'force_upgrade')">{{ actionLabels.force_upgrade }}</button>
            <span v-else class="muted">强制升级需要应用管理权限</span>
          </div>
        </section>
        <div v-if="card.state === 'processing' && card.progress" class="operation-status">
          <dl>
            <dt>当前动作</dt><dd>{{ factLabel(card.progress.verb) }}</dd>
            <dt>步骤</dt><dd>{{ card.progress.stepIndex }} / 3 · {{ factLabel(card.progress.step) }}</dd>
            <dt>下载进度</dt><dd>{{ bytes(card.progress.downloadedBytes) }} / {{ card.progress.totalBytes === null ? '总大小待确认' : bytes(card.progress.totalBytes) }}<span v-if="progressPercent !== null"> · {{ progressPercent }}%</span></dd>
            <dt>开始时间</dt><dd>{{ observedTime(card.progress.startedAt) }}</dd>
            <dt>截止时间</dt><dd>{{ observedTime(card.progress.deadlineAt) }}</dd>
            <dt>操作标识</dt><dd>{{ card.progress.operationId }}</dd>
          </dl>
          <progress v-if="progressPercent !== null" :value="progressPercent" max="100" aria-label="下载进度" />
        </div>
        <dl v-else-if="card.lastOperation">
          <dt>操作</dt><dd>{{ actionLabels[card.lastOperation.action] ?? card.lastOperation.action }}</dd>
          <dt>结果</dt><dd>{{ factLabel(card.lastOperation.result) }}</dd>
          <template v-if="card.lastOperation.reasonCode"><dt>原因</dt><dd>{{ reasonLabel(card.lastOperation.reasonCode) }}</dd></template>
          <template v-if="card.lastOperation.message"><dt>详情</dt><dd>{{ card.lastOperation.message }}</dd></template>
          <dt>完成时间</dt><dd>{{ observedTime(card.lastOperation.finishedAt) }}</dd>
          <dt>操作标识</dt><dd>{{ card.lastOperation.operationId }}</dd>
        </dl>
        <p v-else class="muted">暂无操作记录</p>
        <button v-if="card.state === 'processing'" class="btn operation-refresh" @click="emit('refreshOperation')">刷新进度</button>
      </section>
    </div>
    <section v-if="hasNavigation" class="panel detail-section"><h3>侧栏显示</h3><AppNavigationPreferences :app-id="card.appId" show-state /></section>
    <button class="btn ghost detail-back" @click="emit('back')">返回应用中心</button>
  </section>
</template>

<style scoped>
.appcenter-detail { display: grid; gap: 20px; }
.detail-breadcrumb { display: flex; flex-wrap: wrap; gap: 10px; color: var(--muted); font-size: 13px; }
.detail-breadcrumb button { border: 0; padding: 0; background: none; color: inherit; cursor: pointer; }
.detail-summary, .detail-section { padding: 24px; min-width: 0; background: var(--panel); border: 0.5px solid var(--vf-hairline-outer); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-inner), var(--vf-shadow-card); border-radius: 12px; }
.detail-summary { overflow: visible; }
.detail-title { display: flex; align-items: center; gap: 14px; }
.detail-title h2 { margin: 0; font-size: 22px; }
.detail-title p { margin: 5px 0 0; font-size: 12px; }
.detail-description { line-height: 1.7; }
.detail-state { color: var(--accent); font-size: 13px; }
.operation-refresh { margin-top: 16px; }
.op-blocked { margin-bottom: 20px; padding: 14px 16px; border-radius: 10px; background: var(--subtle); box-shadow: inset 0 0 0 0.5px var(--line); font-size: 12px; }
.op-blocked .op-warn { margin: 0 0 12px; color: var(--amber); font-weight: 500; }
.op-blocked dl { font-size: 12px; gap: 6px 12px; }
.op-blocked p.muted { margin: 12px 0 0; line-height: 1.6; }
.op-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 9px; margin-top: 12px; }
.action-row { flex-wrap: wrap; align-items: center; overflow: visible; }
.detail-action { position: relative; display: inline-flex; outline: none; }
.action-tip { position: absolute; left: 50%; bottom: calc(100% + 8px); z-index: 8; width: max-content; max-width: 240px; transform: translateX(-50%); padding: 8px 10px; border: 0.5px solid var(--vf-hairline-outer); border-radius: 8px; background: var(--panel); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-inner), var(--shadow); color: var(--ink); font-size: 12px; line-height: 1.5; text-align: left; pointer-events: none; opacity: 0; visibility: hidden; }
.detail-action:hover .action-tip, .detail-action:focus-visible .action-tip { opacity: 1; visibility: visible; }
.detail-columns { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 20px; }
.detail-section h3 { font-size: 16px; margin: 0 0 20px; }
dl { display: grid; grid-template-columns: minmax(100px, .5fr) 1fr; gap: 14px 20px; font-size: 13px; margin: 0; }
dt { color: var(--muted); } dd { margin: 0; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; } dd small { display: block; margin-top: 5px; color: var(--muted); }
.detail-tags { display: flex; flex-wrap: wrap; gap: 8px; list-style: none; padding: 0; margin: 0; }
.detail-tags li { padding: 6px 10px; border: 0.5px solid var(--vf-hairline-outer); border-radius: 6px; font-size: 12px; overflow-wrap: anywhere; max-width: 100%; font-variant-numeric: tabular-nums; }
.detail-note { font-size: 12px; line-height: 1.6; margin-top: 18px; }
.detail-back { justify-self: start; }
progress { width: 100%; accent-color: var(--accent); margin-top: 16px; }
@media (max-width: 900px) { .detail-columns { grid-template-columns: 1fr; } }
</style>
