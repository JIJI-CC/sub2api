import { enableAutoUnmount, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const fetchVersion = vi.fn()
const appStoreState = reactive({
  versionLoading: false,
  currentVersion: '0.2.33-jiji.1',
  latestVersion: '0.2.34',
  hasUpdate: true,
  buildType: 'source',
  releaseInfo: {
    name: 'v0.2.34',
    body: 'release notes',
    published_at: '2026-12-28T00:00:00Z',
    html_url: 'https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.34'
  } as { name: string; body: string; published_at: string; html_url: string } | null,
  fetchVersion,
  clearVersionCache: vi.fn()
})

vi.mock('@/stores', () => ({
  useAuthStore: () => ({ isAdmin: true }),
  useAppStore: () => appStoreState
}))
vi.mock('@/api/admin/system', () => ({
  performUpdate: vi.fn(),
  restartService: vi.fn(),
  getRollbackVersions: vi.fn(),
  rollback: vi.fn()
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copied: false, copyToClipboard: vi.fn() })
}))

enableAutoUnmount(afterEach)

describe('VersionBadge (JIJI update notification with disabled online update)', () => {
  beforeEach(() => {
    fetchVersion.mockReset()
    appStoreState.versionLoading = false
    appStoreState.currentVersion = '0.2.33-jiji.1'
    appStoreState.latestVersion = '0.2.34'
    appStoreState.hasUpdate = true
    appStoreState.buildType = 'source'
    appStoreState.releaseInfo = {
      name: 'v0.2.34',
      body: 'release notes',
      published_at: '2026-12-28T00:00:00Z',
      html_url: 'https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.34'
    }
  })

  it('shows upstream update reminder and release link without online update button', async () => {
    const { default: VersionBadge } = await import('@/components/common/VersionBadge.vue')
    const wrapper = mount(VersionBadge)

    expect(fetchVersion).toHaveBeenCalledWith(false)

    // Open dropdown
    await wrapper.get('button').trigger('click')

    expect(wrapper.text()).toContain('v0.2.33-jiji.1')
    expect(wrapper.text()).toContain('v0.2.34')
    expect(wrapper.text()).toContain('version.updateAvailable')
    expect(wrapper.text()).toContain('version.sourceModeHint')
    expect(wrapper.text()).not.toContain('version.updateNow')
    expect(wrapper.text()).not.toContain('version.rollback')

    const releaseLink = wrapper.find('a[href="https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.34"]')
    expect(releaseLink.exists()).toBe(true)

    // Clicking refresh button triggers forced version check
    const refreshBtn = wrapper.find('button[title="version.refresh"]')
    expect(refreshBtn.exists()).toBe(true)
    await refreshBtn.trigger('click')
    expect(fetchVersion).toHaveBeenLastCalledWith(true)
  })

  it('hides rollback entry when up to date under buildType=source', async () => {
    appStoreState.latestVersion = '0.2.33'
    appStoreState.hasUpdate = false
    appStoreState.releaseInfo = {
      name: 'v0.2.33',
      body: 'release notes',
      published_at: '2026-12-28T00:00:00Z',
      html_url: 'https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.33'
    }

    const { default: VersionBadge } = await import('@/components/common/VersionBadge.vue')
    const wrapper = mount(VersionBadge)
    await wrapper.get('button').trigger('click')

    expect(wrapper.text()).toContain('version.upToDate')
    expect(wrapper.text()).toContain('version.viewRelease')
    expect(wrapper.text()).not.toContain('version.rollback')
  })
})
