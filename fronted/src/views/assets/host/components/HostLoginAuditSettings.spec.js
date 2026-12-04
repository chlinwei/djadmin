import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import HostLoginAuditSettings from './HostLoginAuditSettings.vue'
import { getLinuxLoginSettings, updateLinuxLoginSettings } from '@/api/linuxLogin'
import { canConfigureLinuxLogin } from '@/util/linuxLoginPermissions'

vi.mock('@/api/linuxLogin', () => ({ getLinuxLoginSettings: vi.fn(), updateLinuxLoginSettings: vi.fn() }))
vi.mock('@/util/linuxLoginPermissions', () => ({ canConfigureLinuxLogin: vi.fn() }))

const slot = { template: '<div><slot /></div>' }
const tiers = [{ id: 3, name: '短期' }, { id: 5, name: '长期' }]
let wrapper

async function open(settings, allowed = true) {
    canConfigureLinuxLogin.mockReturnValue(allowed)
    getLinuxLoginSettings.mockResolvedValueOnce({ ...settings, tiers })
    wrapper = mount(HostLoginAuditSettings, {
        props: { hostId: 7 },
        global: { stubs: {
            AFormItem: slot, ASpin: slot, ASpace: slot, ATag: slot,
            AAlert: { props: ['message', 'description'], template: '<div>{{ message }} {{ description }}<slot name="action" /></div>' },
            AButton: { template: '<button type="button"><slot /></button>' },
            ASwitch: {
                props: ['checked', 'disabled'], emits: ['update:checked'],
                template: '<input type="checkbox" :checked="checked" :disabled="disabled" @change="$emit(\'update:checked\', $event.target.checked)" />',
            },
            ASelect: {
                props: ['value', 'options', 'disabled'], emits: ['update:value'],
                template: `<select :value="value" :disabled="disabled" @change="$emit('update:value', Number($event.target.value))">
                    <option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option>
                </select>`,
            },
        } },
    })
    await flushPromises()
}

beforeEach(() => vi.resetAllMocks())
afterEach(() => wrapper?.unmount())

it('只读用户可查看已确认状态和档位，不能下发', async () => {
    await open({ enabled: true, applied: true, tier_id: 3 }, false)
    expect(getLinuxLoginSettings).toHaveBeenCalledWith(7)
    expect(wrapper.text()).toContain('已开启')
    expect(wrapper.get('input').element.disabled).toBe(true)
    expect(wrapper.get('select').element.disabled).toBe(true)
    expect(wrapper.get('select').element.value).toBe('3')
    expect(wrapper.find('button').exists()).toBe(false)
})

it('主机表单可提交档位修改和停用，区块没有独立保存按钮', async () => {
    await open({ enabled: true, applied: true, tier_id: 3 })
    updateLinuxLoginSettings
        .mockResolvedValueOnce({ enabled: true, applied: true, tier_id: 5, tiers })
        .mockResolvedValueOnce({ enabled: false, applied: true, tier_id: 5, tiers })
    expect(wrapper.find('button').exists()).toBe(false)
    expect(wrapper.vm.needsSave).toBe(false)
    await wrapper.get('select').setValue('5')
    await expect(wrapper.vm.save()).resolves.toBe(true)
    await flushPromises()
    await wrapper.get('input').setValue(false)
    await expect(wrapper.vm.save()).resolves.toBe(true)
    await flushPromises()
    expect(updateLinuxLoginSettings.mock.calls).toEqual([
        [7, { enabled: true, tier_id: 5 }], [7, { enabled: false, tier_id: 0 }],
    ])
    expect(wrapper.text()).toContain('未开启')
    expect(wrapper.get('select').element.value).toBe('5')
})

it('开启超时后显示未确认状态，并保留档位供重试', async () => {
    await open({ enabled: false, applied: true, tier_id: 0 })
    await wrapper.get('input').setValue(true)
    expect(wrapper.vm.validate()).toBe(false)
    await wrapper.get('select').setValue('5')
    updateLinuxLoginSettings.mockRejectedValueOnce(new Error('Agent 超时'))
    getLinuxLoginSettings.mockResolvedValueOnce({ enabled: true, applied: false, tier_id: 5, tiers })
    await expect(wrapper.vm.save()).resolves.toBe(false)
    await flushPromises()
    expect(updateLinuxLoginSettings).toHaveBeenCalledWith(7, { enabled: true, tier_id: 5 })
    expect(wrapper.text()).toContain('Agent 未确认（计划开启）')
    expect(wrapper.text()).toContain('Agent 超时')
    expect(wrapper.get('select').element.value).toBe('5')
    expect(wrapper.vm.needsSave).toBe(true)
})
