<script setup lang="ts">
import { computed, watch } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useHostStore } from '../platform/hostStore'
import { resolveSettingsDomain, visibleSettingsTabs } from '../platform/settingsRoutes'
import DesktopOAuthConsent from '../components/DesktopOAuthConsent.vue'
import StudioAccountTab from '../components/settings/StudioAccountTab.vue'
import StudioPreferencesTab from '../components/settings/StudioPreferencesTab.vue'
import StudioServerTab from '../components/settings/StudioServerTab.vue'
import StudioClientsTab from '../components/settings/StudioClientsTab.vue'
import StudioMembers from '../components/StudioMembers.vue'

const host = useHostStore()
const route = useRoute()
const router = useRouter()

const isAdmin = computed(() => host.connected && host.identity.roles?.includes('admin') === true)
const roleKnown = computed(() => host.sessionStatus !== 'loading')
const tabs = computed(() => visibleSettingsTabs(isAdmin.value))

const resolved = computed(() => resolveSettingsDomain(route.path, isAdmin.value, roleKnown.value))
const activeDomain = computed(() => resolved.value.domain)

watch(
  () => [route.path, isAdmin.value, roleKnown.value] as const,
  () => {
    const target = resolveSettingsDomain(route.path, isAdmin.value, roleKnown.value)
    if (target.redirect && target.redirect !== route.path) {
      void router.replace({ path: target.redirect, query: route.query })
    }
  },
  { immediate: true },
)
</script>

<template>
  <main class="main settings-main">
    <div class="settings-container">
      <header class="page-heading">
        <div>
          <h1>账号与设置</h1>
          <p>管理个人身份安全、本机内容显示偏好、Station 服务器信息、MCP 客户端密钥与团队成员。</p>
        </div>
      </header>

      <nav class="studio-app-tabs" aria-label="账号与设置分区">
        <RouterLink
          v-for="tab in tabs"
          :key="tab.domain"
          :to="{ path: tab.path, query: route.query }"
          class="studio-tab-link"
          :class="{ active: activeDomain === tab.domain }"
          :aria-current="activeDomain === tab.domain ? 'page' : undefined"
        >
          {{ tab.label }}
        </RouterLink>
      </nav>

      <section class="settings-panel">
        <StudioAccountTab v-if="activeDomain === 'account'" />
        <StudioPreferencesTab v-else-if="activeDomain === 'preferences'" />
        <StudioServerTab v-else-if="activeDomain === 'server'" />
        <StudioClientsTab v-else-if="activeDomain === 'clients'" />
        <StudioMembers v-else-if="activeDomain === 'members' && isAdmin" />
      </section>
    </div>

    <DesktopOAuthConsent />
  </main>
</template>

<style scoped>
.settings-main {
  min-width: 0;
  padding: 32px 44px 52px;
}
.settings-container {
  max-width: 1160px;
  margin: 0 auto;
}
.page-heading {
  display: flex;
  justify-content: space-between;
  align-items: flex-end;
  gap: 20px;
  margin-bottom: 14px;
}
.page-heading h1 {
  font-size: 26px;
  line-height: 1.25;
  letter-spacing: -0.6px;
  font-weight: 650;
  margin: 0 0 4px;
}
.page-heading p {
  margin: 0;
  color: var(--muted);
  font-size: 13px;
}
.studio-app-tabs {
  display: flex;
  align-items: center;
  gap: 26px;
  border-bottom: 1px solid var(--line-strong, var(--vf-hairline-outer));
  margin-bottom: 24px;
  overflow-x: auto;
}
.studio-tab-link {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 10px 2px 11px;
  font-size: 13.5px;
  font-weight: 550;
  color: var(--muted);
  border-bottom: 2px solid transparent;
  margin-bottom: -1px;
  white-space: nowrap;
  text-decoration: none;
  transition: color 140ms ease, border-color 140ms ease;
}
.studio-tab-link:hover {
  color: var(--ink);
}
.studio-tab-link.active {
  color: var(--accent);
  border-bottom-color: var(--accent);
  font-weight: 650;
}
@media (max-width: 720px) {
  .settings-main {
    padding: 22px 16px 36px;
  }
  .studio-app-tabs {
    gap: 16px;
  }
}
</style>
