import { onActivated, onDeactivated, onScopeDispose, ref, watch } from 'vue'

// 仅处理「何时提交」。分页、已生效的查询条件及迟到响应由拥有列表的页面维护。
export function useListFilter(submit) {
  let timer
  let submittedThisTurn = false
  let resumePending = false
  const ready = ref(false)
  function cancel() {
    clearTimeout(timer)
    timer = undefined
    resumePending = false
    ready.value = false
  }
  function submitNow() {
    cancel()
    submittedThisTurn = true
    queueMicrotask(() => { submittedThisTurn = false })
    return submit()
  }
  function schedule(value) {
    cancel()
    if (value === '' || value == null) {
      // Ant 清空会连续发 update:value 和 search；同一轮若显式提交，只查询一次。
      ready.value = !submittedThisTurn
    } else {
      timer = setTimeout(() => { ready.value = true }, 350)
    }
  }
  // 通过 Vue 执行延迟回调，异步加载异常也能进入组件的错误处理链。
  watch(ready, (run) => { if (run) return submitNow() })
  // 缓存页保留输入值。切走时不发请求，回来时补交未完成的输入，避免文字与列表永久不符。
  onDeactivated(() => {
    const pending = timer !== undefined || ready.value
    cancel()
    resumePending = pending
  })
  onActivated(() => { if (resumePending) return submitNow() })
  onScopeDispose(cancel)
  return { schedule, submitNow, cancel }
}
