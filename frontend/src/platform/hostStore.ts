import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { request } from './client'
import { readHostSession } from './session'
import { withHedge } from './attempts'
import { stationHealth } from './stationHealth'
import { effectiveServerDisplayName } from './settingsRoutes'
import type { HostIdentity } from './session'
export type { HostIdentity } from './session'

export const useHostStore = defineStore('host', () => {
  const connected = ref(false)
  const identity = ref<HostIdentity>({})
  const stationNameOverride = ref<string | null>(null)
  const healthLoading = ref(false)
  let healthRequest = 0
  const clusterHost = computed(() => identity.value.station_id || '未连接')
  const coreStatus = ref<string | null>(null)
  const loginOpen = ref(false)
  const sessionStatus = ref<'loading' | 'authenticated' | 'anonymous' | 'error'>('loading')
  let identityEpoch = 0

  const clusterName = computed(() => {
    const override = stationNameOverride.value?.trim()
    if (override) return override
    return effectiveServerDisplayName(identity.value, connected.value)
  })

  const displayName = computed(() => {
    return (
      identity.value.username ||
      (connected.value
        ? '当前用户'
        : sessionStatus.value === 'loading'
          ? '读取中'
          : sessionStatus.value === 'error'
            ? '身份读取失败'
            : '未登录')
    )
  })

  const teamName = computed(() => {
    return identity.value.organization_name || (connected.value ? '未分配组织' : '等待连接 Station')
  })

  const avatar = computed(() => {
    const name = displayName.value
    if (!name || name === '等待连接') return 'VF'
    return name.slice(0, 2).toUpperCase()
  })

  const clusterMeta = computed(() => {
    if (!connected.value) return '等待连接 Station'
    return clusterName.value
  })

  function currentEpoch(): number {
    return identityEpoch
  }

  function setIdentity(nextIdentity: HostIdentity) {
    identityEpoch++
    identity.value = nextIdentity || {}
    stationNameOverride.value = null
    connected.value = Boolean(nextIdentity && (nextIdentity.username || nextIdentity.user_id))
    sessionStatus.value = connected.value ? 'authenticated' : 'anonymous'
    if (connected.value) loginOpen.value = false
    coreStatus.value = null
    healthRequest++
    healthLoading.value = false
  }

  function applyServerEffectiveName(effectiveName: string, expectedEpoch?: number) {
    if (expectedEpoch !== undefined && expectedEpoch !== identityEpoch) return
    if (!connected.value) return
    const trimmed = effectiveName.trim()
    if (!trimmed) return
    stationNameOverride.value = trimmed
    identity.value = { ...identity.value, station_name: trimmed }
  }

  async function fetchSession(shouldPromptLogin: () => boolean = () => true) {
    const epoch = identityEpoch
    sessionStatus.value = 'loading'
    const result = await readHostSession(
      () =>
        withHedge(
          signal => request({ path: 'me', method: 'GET' }, { realOnly: true, signal }),
          new AbortController().signal,
          600,
          3,
          4000,
        ),
      () => epoch === identityEpoch,
    )
    if (epoch !== identityEpoch || result.status === 'superseded') return null
    if (result.status === 'authenticated') {
      setIdentity(result.identity)
      return result.identity
    }
    setIdentity({})
    sessionStatus.value = result.status
    if (result.status === 'anonymous' && shouldPromptLogin()) loginOpen.value = true
    return null
  }

  async function fetchCluster() {
    const epoch = identityEpoch
    const stationId = identity.value.station_id
    if (!connected.value || !stationId || healthLoading.value) return
    const current = ++healthRequest
    healthLoading.value = true
    const abort = new AbortController()
    const timeout = setTimeout(() => abort.abort(), 10000)
    try {
      const res = await request({ path: 'health', method: 'GET' }, { realOnly: true, signal: abort.signal })
      const data = res.status === 200 ? await res.json() : null
      if (epoch !== identityEpoch || current !== healthRequest) return
      const health = stationHealth(data, stationId)
      coreStatus.value = health.status
    } catch {
      if (epoch === identityEpoch && current === healthRequest) coreStatus.value = null
    } finally {
      clearTimeout(timeout)
      if (current === healthRequest) healthLoading.value = false
    }
  }

  async function init(shouldPromptLogin: () => boolean = () => true) {
    await fetchSession(shouldPromptLogin)
  }

  return {
    connected,
    identity,
    clusterName,
    clusterHost,
    coreStatus,
    healthLoading,
    loginOpen,
    sessionStatus,
    displayName,
    teamName,
    avatar,
    clusterMeta,
    currentEpoch,
    setIdentity,
    applyServerEffectiveName,
    fetchSession,
    fetchCluster,
    init,
  }
})
