import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// The layout pulls the feature flags from /info; the mock is the single knob
// the tests turn.
const infoGet = vi.hoisted(() => vi.fn())

vi.mock('../api/info', () => ({
  infoApi: { get: infoGet },
}))

// Platform-admin-only update banner; never called with isAdmin: false, but the
// module must resolve for the layout to mount.
const getUpdate = vi.hoisted(() => vi.fn())
vi.mock('../api/admin', () => ({
  adminApi: { getUpdate, dismissUpdate: vi.fn() },
}))

vi.mock('../stores/auth', () => ({
  useAuthStore: () => ({
    isAdmin: false,
    user: { name: 'Test User', email: 'test@example.dev' },
    logout: vi.fn().mockResolvedValue(undefined),
  }),
}))

vi.mock('../stores/theme', () => ({
  useThemeStore: () => ({ isDark: false, mode: 'light', toggle: vi.fn(), setMode: vi.fn() }),
}))

vi.mock('../stores/workspace', () => ({
  useWorkspaceStore: () => ({
    isWorkspaceContext: false,
    isWorkspaceAdmin: false,
    currentWorkspaceIsSystem: false,
    currentWorkspaceId: null,
    currentWorkspace: null,
    contextLabel: 'Personal',
    workspaces: [],
    workspaceDisplayName: (ws: { name: string } | null) => ws?.name ?? 'Personal',
    fetchWorkspaces: vi.fn(),
    setWorkspace: vi.fn(),
  }),
}))

// The real components pull in stores and APIs the layout tests do not need.
vi.mock('../components/NotificationBell.vue', () => ({
  default: { name: 'NotificationBell', template: '<div class="notification-bell-stub" />' },
}))
vi.mock('../components/EmailVerificationBanner.vue', () => ({
  default: { name: 'EmailVerificationBanner', template: '<div />' },
}))
vi.mock('../components/ImpersonationBanner.vue', () => ({
  default: { name: 'ImpersonationBanner', template: '<div />' },
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ path: '/', query: {}, params: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

import DashboardLayout from './DashboardLayout.vue'

function envelope(features: Record<string, boolean> | undefined) {
  return {
    data: {
      success: true,
      data: {
        name: 'Posta',
        version: 'v1.0.0',
        commit_id: 'abc1234',
        openapi_docs: true,
        features,
      },
    },
  }
}

async function mountLayout(features: Record<string, boolean> | undefined) {
  infoGet.mockResolvedValue(envelope(features))
  const wrapper = mount(DashboardLayout, {
    global: {
      stubs: { RouterLink: { template: '<a><slot /></a>' }, RouterView: true },
    },
  })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  infoGet.mockReset()
  getUpdate.mockReset()
})

describe('DashboardLayout feature-flag navigation', () => {
  it('hides Messages/Forms/Spam Filters and Inbound Emails when their flags are off', async () => {
    const wrapper = await mountLayout({
      messages_enabled: false,
      inbound_enabled: false,
      relay_enabled: true,
      metrics_enabled: true,
    })

    const text = wrapper.text()
    expect(text).not.toContain('Inbound Emails')
    expect(text).not.toContain('Spam Filters')
    expect(text).not.toContain('Forms')
    // "Messages" as a nav label only exists on the messages entry; Message
    // History is a separate item and does not carry the plural.
    expect(wrapper.findAll('.nav-label').map(l => l.text())).not.toContain('Messages')

    // Everything else stays visible.
    expect(text).toContain('Emails')
    expect(text).toContain('Campaigns')
    expect(text).toContain('Inbound') // the section header remains
  })

  it('shows the gated entries when the flags are on', async () => {
    const wrapper = await mountLayout({
      messages_enabled: true,
      inbound_enabled: true,
      relay_enabled: true,
      metrics_enabled: false,
    })

    const text = wrapper.text()
    expect(text).toContain('Inbound Emails')
    expect(text).toContain('Forms')
    expect(text).toContain('Spam Filters')
    expect(wrapper.findAll('.nav-label').map(l => l.text())).toContain('Messages')
  })

  it('fails open when /info carries no features object (older backend)', async () => {
    const wrapper = await mountLayout(undefined)

    const text = wrapper.text()
    expect(text).toContain('Inbound Emails')
    expect(text).toContain('Forms')
    expect(text).toContain('Spam Filters')
  })

  it('fails open when /info itself fails', async () => {
    infoGet.mockRejectedValue(new Error('info down'))
    const wrapper = mount(DashboardLayout, {
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' }, RouterView: true } },
    })
    await flushPromises()

    const text = wrapper.text()
    expect(text).toContain('Inbound Emails')
    expect(text).toContain('Forms')
    expect(text).toContain('Emails')
  })
})

describe('DashboardLayout footer', () => {
  it('links the repository by name and shows the build commit from /info', async () => {
    const wrapper = await mountLayout({ messages_enabled: true, inbound_enabled: true, relay_enabled: true, metrics_enabled: true })

    const link = wrapper.find('.footer-link')
    expect(link.attributes('href')).toBe('https://github.com/ReForwarder/ReForwarder')
    expect(link.text()).toContain('ReForwarder/ReForwarder')

    // Credit: "built by idk dev" → builtbyidk.dev; the old credit name is gone.
    const credit = wrapper.find('.footer-left a[href="https://builtbyidk.dev"]')
    expect(credit.exists()).toBe(true)
    expect(credit.text()).toBe('built by idk dev')
    expect(wrapper.text()).not.toContain('Jonas Kaninda')

    const version = wrapper.find('.footer-version')
    expect(version.text()).toContain('v1.0.0')
    expect(version.text()).toContain('(abc1234)')
    expect(version.attributes('title')).toBe('Commit: abc1234')
  })

  it('never renders the Docker-default "unknown" commit as a hash', async () => {
    infoGet.mockResolvedValue({
      data: { success: true, data: { name: 'Posta', version: 'dev', commit_id: 'unknown', openapi_docs: true, features: {} } },
    })
    const wrapper = mount(DashboardLayout, {
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' }, RouterView: true } },
    })
    await flushPromises()

    const version = wrapper.find('.footer-version')
    expect(version.text()).toContain('vdev')
    expect(version.text()).not.toContain('(')
    expect(version.attributes('title')).toBe('')
  })

  it('does not duplicate the commit when the version already carries it (untagged describe)', async () => {
    // git describe without tags yields the commit itself as the version; the
    // footer must then show "v1f24ace" once, not "v1f24ace (1f24ace)".
    infoGet.mockResolvedValue({
      data: { success: true, data: { name: 'Posta', version: '1f24ace', commit_id: '1f24ace', openapi_docs: true, features: {} } },
    })
    const wrapper = mount(DashboardLayout, {
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' }, RouterView: true } },
    })
    await flushPromises()

    const version = wrapper.find('.footer-version')
    expect(version.text()).toContain('v1f24ace')
    expect(version.text()).not.toContain('(')
    expect(version.attributes('title')).toBe('')
  })

  it('refreshes the deployed build identity periodically so open tabs track deploys', async () => {
    vi.useFakeTimers()
    try {
      const wrapper = await mountLayout({ messages_enabled: true, inbound_enabled: true, relay_enabled: true, metrics_enabled: true })
      expect(infoGet).toHaveBeenCalledTimes(1)

      infoGet.mockResolvedValue({
        data: { success: true, data: { name: 'Posta', version: '0.1.2', commit_id: '2bb547c', openapi_docs: true, features: {} } },
      })
      await vi.advanceTimersByTimeAsync(60_000)
      await flushPromises()

      expect(infoGet).toHaveBeenCalledTimes(2)
      expect(wrapper.find('.footer-version').text()).toContain('(2bb547c)')
    } finally {
      vi.useRealTimers()
    }
  })

  it('hides the commit segment when /info carries no commit_id at all', async () => {
    infoGet.mockResolvedValue({
      data: { success: true, data: { name: 'Posta', version: 'v1.2.3', commit_id: '', openapi_docs: true, features: {} } },
    })
    const wrapper = mount(DashboardLayout, {
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' }, RouterView: true } },
    })
    await flushPromises()

    const version = wrapper.find('.footer-version')
    expect(version.text()).toContain('v1.2.3')
    expect(version.text()).not.toContain('(')
  })
})
