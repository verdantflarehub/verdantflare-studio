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
import StudioOrganizations from '../components/settings/StudioOrganizations.vue'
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
          <p v-if="activeDomain === 'clients'">仅桌面助手需要连接，网页版登录即可使用。同一助手内的 VF 技能共用连接。</p>
          <p v-else>管理个人账号、偏好、服务器和团队访问。</p>
        </div>
      </header>

      <nav class="studio-app-tabs" aria-label="账号与设置分区">
        <div class="tabs-group">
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
        </div>
      </nav>

      <section class="settings-panel">
        <StudioAccountTab v-if="activeDomain === 'account'" />
        <StudioPreferencesTab v-else-if="activeDomain === 'preferences'" />
        <StudioServerTab v-else-if="activeDomain === 'server'" />
        <StudioClientsTab v-else-if="activeDomain === 'clients'" />
        <StudioMembers v-else-if="activeDomain === 'members' && isAdmin" />
        <StudioOrganizations v-else-if="activeDomain === 'organizations' && host.connected && host.identity.user_id"
          :key="JSON.stringify([host.identity.user_id,host.identity.organization_id,host.identity.roles])" :admin="isAdmin" :user="host.identity.user_id" />
        <p v-else-if="activeDomain === 'organizations'">登录后查看组织。</p>
      </section>
    </div>

    <DesktopOAuthConsent />
  </main>
</template>

<style scoped>
.settings-main {
  width: 100%;
  min-width: 0;
  padding: 24px 36px 48px 36px;
}
.settings-container {
  width: 100%;
  max-width: 100%;
  margin: 0;
}
.page-heading {
  display: flex;
  justify-content: space-between;
  align-items: flex-end;
  gap: 20px;
  margin-bottom: 12px;
}
.page-heading h1 {
  font-size: 26px;
  line-height: 1.25;
  letter-spacing: -0.4px;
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
  justify-content: space-between;
  gap: 24px;
  min-height: 40px;
  border-bottom: 0.5px solid var(--line-strong, var(--vf-hairline-outer));
  margin: 0 0 16px;
  padding: 0;
  overflow: visible;
}
.tabs-group {
  display: flex;
  align-items: center;
  gap: 28px;
  flex-wrap: wrap;
}
.studio-tab-link {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  height: 40px;
  padding: 0 0 8px;
  font-size: 14px;
  font-weight: 500;
  color: var(--muted);
  border-bottom: 2px solid transparent;
  margin-bottom: -1px;
  white-space: nowrap;
  text-decoration: none;
  transition: color 150ms ease, border-color 150ms ease;
}
.studio-tab-link:hover {
  color: var(--ink);
}
.studio-tab-link.active {
  color: var(--accent);
  border-bottom-color: var(--accent);
  font-weight: 600;
}
@media (max-width: 720px) {
  .settings-main {
    padding: 20px 16px 36px;
  }
  .tabs-group {
    gap: 16px;
  }
}
</style>
