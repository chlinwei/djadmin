import { mount } from '@vue/test-utils'
import { Input } from 'ant-design-vue'
import { defineComponent, nextTick, ref } from 'vue'
import { afterEach, expect, it, vi } from 'vitest'
import { useListFilter } from './listFilter'

let wrapper
afterEach(() => {
  wrapper?.unmount()
  vi.useRealTimers()
})

function setup() {
  vi.useFakeTimers()
  const submit = vi.fn()
  const List = defineComponent({
    components: { AInputSearch: Input.Search },
    setup() {
      const text = ref('')
      return { text, ...useListFilter(() => submit(text.value)) }
    },
    template: '<a-input-search v-model:value="text" allow-clear @change="schedule($event.target.value)" @search="submitNow" />',
  })
  wrapper = mount({
    components: { List }, setup: () => ({ visible: ref(true) }),
    template: '<KeepAlive><List v-if="visible" /></KeepAlive>',
  })
  return { input: wrapper.get('input'), submit }
}

it('waits for the last edit; Enter and the Ant clear button each submit just once', async () => {
  const { input, submit } = setup()
  await input.setValue('a')
  await vi.advanceTimersByTimeAsync(200)
  await input.setValue('ab')
  await vi.advanceTimersByTimeAsync(349)
  expect(submit).not.toHaveBeenCalled()
  await vi.advanceTimersByTimeAsync(1)
  expect(submit.mock.calls).toEqual([['ab']])
  await input.setValue('abc')
  await input.trigger('keydown', { key: 'Enter', keyCode: 13 })
  await vi.advanceTimersByTimeAsync(350)
  await wrapper.get('.ant-input-clear-icon').trigger('click')
  await vi.advanceTimersByTimeAsync(350)
  expect(submit.mock.calls).toEqual([['ab'], ['abc'], ['']])
})

it('does not query during IME composition or after deactivation', async () => {
  const { input, submit } = setup()
  await input.trigger('compositionstart')
  input.element.value = 'pin'
  await input.trigger('input')
  await vi.advanceTimersByTimeAsync(350)
  expect(submit).not.toHaveBeenCalled()
  input.element.value = '拼'
  await input.trigger('compositionend')
  await vi.advanceTimersByTimeAsync(350)
  expect(submit.mock.calls).toEqual([['拼']])
  await input.setValue('pending')
  wrapper.vm.visible = false
  await nextTick()
  await vi.advanceTimersByTimeAsync(350)
  expect(submit).toHaveBeenCalledTimes(1)
  wrapper.vm.visible = true
  await nextTick()
  expect(submit.mock.calls).toEqual([['拼'], ['pending']])
})
