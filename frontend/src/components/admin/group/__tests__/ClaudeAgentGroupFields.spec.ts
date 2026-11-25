import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { expect, it, vi } from 'vitest'
import ClaudeAgentGroupFields from '../ClaudeAgentGroupFields.vue'

const list = vi.hoisted(() => vi.fn())
vi.mock('@/api/admin/groups', () => ({ getClaudeCodeVersions: list }))

it('loads version choices independently and keeps regression fixture state local to its group', async () => {
  list.mockResolvedValue([{ version: '2.1.330', last_seen: '2026-11-24T12:00:00Z', sample_day: '2026-11-24', sample_count: 4 }])
  const i18n = createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false })
  const wrapper = mount(ClaudeAgentGroupFields, {
    props: { enabled: false, version: '2.1.326', groupId: 10 },
    global: { plugins: [i18n] },
  })
  await flushPromises()
  await vi.waitFor(() => expect(wrapper.findAll('select')).toHaveLength(2))
  const [versions, fixtures] = wrapper.findAll('select')
  expect(versions.findAll('option').map(option => option.element.value)).toEqual(['', '2.1.326', '2.1.330'])
  await versions.setValue('2.1.330')
  expect(wrapper.emitted('update:version')).toEqual([['2.1.330']])
  await fixtures.setValue('C')
  await wrapper.get('input[type="number"]').setValue('7')
  await wrapper.get('details button').trigger('click')
  expect(JSON.parse(localStorage.getItem('sub2api:group:10:local-claude-fixture')!)).toMatchObject({
    cc_prompt_index: 4, cc_turn_index: 7, cc_turn_origin: 'human',
  })
  await wrapper.setProps({ groupId: 11 })
  expect(fixtures.element.value).toBe('A')
  await wrapper.setProps({ groupId: 10 })
  expect(fixtures.element.value).toBe('C')
  expect(wrapper.get<HTMLInputElement>('input[type="number"]').element.value).toBe('7')
  expect(list).toHaveBeenCalledTimes(1)
  localStorage.removeItem('sub2api:group:10:local-claude-fixture')
})
