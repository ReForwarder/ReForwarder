import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// The create/edit calls are the assertion target: the wizard must send the
// chosen domain scope, and Edit must PUT the prefilled name and username.
const smtpRelayApi = vi.hoisted(() => ({
  list: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
  revoke: vi.fn(),
  delete: vi.fn(),
}))

vi.mock('../../api/smtpRelay', () => ({ smtpRelayApi }))

const domainsApi = vi.hoisted(() => ({
  list: vi.fn(),
}))

vi.mock('../../api/domains', () => ({ domainsApi }))

const notify = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn() }))
vi.mock('../../stores/notification', () => ({ useNotificationStore: () => notify }))

// Mutable so each test can flip edit rights on the workspace store.
const wsState = vi.hoisted(() => ({ canEdit: true }))
vi.mock('../../stores/workspace', () => ({
  useWorkspaceStore: () => ({ canEdit: wsState.canEdit }),
}))

vi.mock('../../composables/useConfirm', () => ({
  useConfirm: () => ({ confirm: vi.fn().mockResolvedValue(false) }),
}))

const infoGet = vi.hoisted(() => vi.fn())
vi.mock('../../api/info', () => ({
  infoApi: { get: infoGet },
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

import SmtpCredentials from './SmtpCredentials.vue'

const credRow = {
  id: 7,
  workspace_id: 1,
  user_id: 1,
  name: 'Legacy App',
  username: 'legacy-app-a1b2',
  revoked: false,
  allowed_ips: ['192.168.1.1'],
  domain_scope: 'multiple',
  domain: null,
  created_at: '2026-01-01T00:00:00Z',
  last_used_at: null,
}

const revokedRow = {
  ...credRow,
  id: 8,
  name: 'Old Job',
  username: 'old-job-c3d4',
  revoked: true,
  domain_scope: 'single',
  domain: 'example.dev',
}

const createdResponse = {
  id: 9,
  name: 'New Credential',
  username: 'new-credential-x1y2',
  password: 'the-password',
  host: 'smtp.reforwarder.test',
  port: 2525,
  encryption: 'none',
  created_at: '2026-01-02T00:00:00Z',
  message: 'Save this password securely. It will not be shown again.',
}

const verifiedDomain = {
  id: 5,
  user_id: 1,
  domain: 'example.dev',
  ownership_verified: true,
  spf_verified: true,
  dkim_verified: false,
  dmarc_verified: true,
  verification_token: 'tok',
  created_at: '2026-01-01T00:00:00Z',
}

const unverifiedDomain = {
  ...verifiedDomain,
  id: 6,
  domain: 'pending.dev',
  ownership_verified: false,
}

function paginated(data: unknown[]) {
  return {
    data: {
      success: true,
      data,
      pageable: { current_page: 0, size: 20, total_pages: 1, total_elements: data.length, empty: data.length === 0 },
    },
  }
}

async function mountPage() {
  const wrapper = mount(SmtpCredentials, {
    global: { stubs: { Pagination: true } },
  })
  await flushPromises()
  return wrapper
}

async function mountAndOpenCreate() {
  const wrapper = await mountPage()
  await wrapper.findAll('button').find(b => b.text() === 'Create Credential')!.trigger('click')
  await flushPromises()
  return wrapper
}

function createButton(wrapper: ReturnType<typeof mount>) {
  return wrapper.findAll('button').find(b => b.text() === 'Create')!
}

beforeEach(() => {
  vi.clearAllMocks()
  wsState.canEdit = true
  smtpRelayApi.list.mockResolvedValue(paginated([credRow, revokedRow]))
  smtpRelayApi.create.mockResolvedValue({ data: { success: true, data: createdResponse } })
  smtpRelayApi.update.mockResolvedValue({ data: { success: true, data: credRow } })
  domainsApi.list.mockResolvedValue(paginated([verifiedDomain, unverifiedDomain]))
  infoGet.mockResolvedValue({ data: { success: true, data: { openapi_docs: false } } })
})

describe('SMTP credential create wizard', () => {
  it('opens with the domain-scope question and both radio options', async () => {
    const wrapper = await mountAndOpenCreate()

    expect(domainsApi.list).toHaveBeenCalledWith(0, 100)
    const text = wrapper.text()
    expect(text).toContain('How many domains do you need email users for?')
    expect(text).toContain('Multiple domains — send as any verified domain of this workspace')
    expect(text).toContain('Single domain — lock this credential to one domain')
    // Multiple is the default: the select only appears once Single is picked.
    expect(wrapper.find('select').exists()).toBe(false)
  })

  it('reveals a domain select with only verified domains when Single is chosen', async () => {
    const wrapper = await mountAndOpenCreate()

    const radios = wrapper.findAll('input[type="radio"]')
    expect(radios.length).toBe(2)
    await radios[1]!.setValue(true)
    await flushPromises()

    const select = wrapper.find('select')
    expect(select.exists()).toBe(true)
    const options = select.findAll('option').map(o => o.text())
    expect(options).toContain('Select domain')
    expect(options).toContain('example.dev')
    expect(options).not.toContain('pending.dev')
  })

  it('keeps Create disabled until a domain is picked, then submits the single-scope payload', async () => {
    const wrapper = await mountAndOpenCreate()

    await wrapper.findAll('input[type="radio"]')[1]!.setValue(true)
    await wrapper.find('input[placeholder="e.g. Legacy App, Staging"]').setValue('Locked Sender')
    expect(createButton(wrapper).attributes('disabled')).toBeDefined()

    await wrapper.find('select').setValue('example.dev')
    expect(createButton(wrapper).attributes('disabled')).toBeUndefined()

    await createButton(wrapper).trigger('click')
    await flushPromises()

    expect(smtpRelayApi.create).toHaveBeenCalledTimes(1)
    expect(smtpRelayApi.create).toHaveBeenCalledWith({ name: 'Locked Sender', domain_scope: 'single', domain: 'example.dev' })
    // Two-phase flow: the create modal closes and the one-time credential modal opens.
    expect(wrapper.text()).toContain('SMTP Credential Created')
    expect(notify.success).toHaveBeenCalledWith('SMTP credential created')
  })

  it('submits the default Multiple scope without a domain', async () => {
    const wrapper = await mountAndOpenCreate()

    await wrapper.find('input[placeholder="e.g. Legacy App, Staging"]').setValue('Broad Send')
    await createButton(wrapper).trigger('click')
    await flushPromises()

    expect(smtpRelayApi.create).toHaveBeenCalledWith({ name: 'Broad Send', domain_scope: 'multiple' })
  })

  it('rejects an invalid custom username inline without calling the API', async () => {
    const wrapper = await mountAndOpenCreate()

    await wrapper.find('input[placeholder="e.g. Legacy App, Staging"]').setValue('Bad Sender')
    await wrapper.find('input[placeholder="Auto-generated if left empty"]').setValue('Bad User')
    await createButton(wrapper).trigger('click')
    await flushPromises()

    expect(wrapper.find('.form-error').exists()).toBe(true)
    expect(wrapper.find('.form-error').text()).toContain('must start with a letter or digit')
    expect(smtpRelayApi.create).not.toHaveBeenCalled()
  })

  it('warns and keeps Create disabled when no verified domain exists for Single scope', async () => {
    domainsApi.list.mockResolvedValue(paginated([unverifiedDomain]))
    const wrapper = await mountAndOpenCreate()

    await wrapper.findAll('input[type="radio"]')[1]!.setValue(true)
    await wrapper.find('input[placeholder="e.g. Legacy App, Staging"]').setValue('Locked Sender')
    await flushPromises()

    expect(wrapper.text()).toContain('No verified domains — add and verify a domain first')
    expect(createButton(wrapper).attributes('disabled')).toBeDefined()
    expect(smtpRelayApi.create).not.toHaveBeenCalled()
  })

  it('toasts the failure and keeps Create disabled when the domains list fails to load', async () => {
    domainsApi.list.mockRejectedValue(new Error('network down'))
    const wrapper = await mountAndOpenCreate()

    expect(notify.error).toHaveBeenCalledWith('Failed to load domains')
    await wrapper.findAll('input[type="radio"]')[1]!.setValue(true)
    await wrapper.find('input[placeholder="e.g. Legacy App, Staging"]').setValue('Locked Sender')
    await flushPromises()

    expect(wrapper.find('select').findAll('option').length).toBe(1)
    expect(createButton(wrapper).attributes('disabled')).toBeDefined()
    expect(smtpRelayApi.create).not.toHaveBeenCalled()
  })
})

describe('SMTP credential edit flow', () => {
  it('offers Edit on active rows only, and revoked rows keep Delete', async () => {
    const wrapper = await mountPage()

    const editButtons = wrapper.findAll('button').filter(b => b.text() === 'Edit')
    expect(editButtons.length).toBe(1)
    expect(wrapper.findAll('button').some(b => b.text() === 'Delete')).toBe(true)
    // The single-scope revoked row surfaces the domain it is locked to.
    expect(wrapper.text()).toContain('domain: example.dev')
  })

  it('opens prefilled from the row', async () => {
    const wrapper = await mountPage()

    await wrapper.findAll('button').find(b => b.text() === 'Edit')!.trigger('click')
    expect(wrapper.text()).toContain('Edit SMTP Credential')

    const inputs = wrapper.findAll('input')
    expect((inputs[0]!.element as HTMLInputElement).value).toBe('Legacy App')
    expect((inputs[1]!.element as HTMLInputElement).value).toBe('legacy-app-a1b2')
  })

  it('saves the edited fields and toasts success', async () => {
    const wrapper = await mountPage()

    await wrapper.findAll('button').find(b => b.text() === 'Edit')!.trigger('click')
    const inputs = wrapper.findAll('input')
    await inputs[0]!.setValue('Renamed App')
    await inputs[1]!.setValue('renamed-user')
    await wrapper.findAll('button').find(b => b.text() === 'Update')!.trigger('click')
    await flushPromises()

    expect(smtpRelayApi.update).toHaveBeenCalledWith(7, { name: 'Renamed App', username: 'renamed-user' })
    expect(notify.success).toHaveBeenCalledWith('SMTP credential updated')
    expect(wrapper.text()).not.toContain('Edit SMTP Credential')
  })

  it('rejects an invalid username inline without calling the API', async () => {
    const wrapper = await mountPage()

    await wrapper.findAll('button').find(b => b.text() === 'Edit')!.trigger('click')
    const inputs = wrapper.findAll('input')
    await inputs[0]!.setValue('Renamed App')
    await inputs[1]!.setValue('Not Valid!')
    expect(wrapper.find('.form-error').exists()).toBe(true)
    await wrapper.findAll('button').find(b => b.text() === 'Update')!.trigger('click')
    await flushPromises()

    expect(smtpRelayApi.update).not.toHaveBeenCalled()
  })

  it('toasts the API error when the update fails', async () => {
    smtpRelayApi.update.mockRejectedValue({
      response: {
        status: 409,
        data: { success: false, error: { code: 'conflict', message: 'username already taken' } },
      },
    })
    const wrapper = await mountPage()

    await wrapper.findAll('button').find(b => b.text() === 'Edit')!.trigger('click')
    await wrapper.findAll('button').find(b => b.text() === 'Update')!.trigger('click')
    await flushPromises()

    expect(smtpRelayApi.update).toHaveBeenCalledWith(7, { name: 'Legacy App', username: 'legacy-app-a1b2' })
    expect(notify.error).toHaveBeenCalledWith('username already taken')
  })
})
