# 问题记录：Modal `destroyOnClose` 与 `a-select` 挂载容器冲突导致 `insertBefore` 白屏

- **日期**：2026-12-15
- **状态**：已修复（`fronted/src/util/popupContainer.js`）
- **关联架构文档**：[前端多标签页与 KeepAlive 缓存](../architecture/FRONTEND_TABS_CACHE.md)

## 现象

在开启 `destroyOnClose` 的 `<a-modal>` 内展开过 `<a-select :getPopupContainer="getPopupContainer">`，点击保存或取消关闭弹窗时，控制台抛出：

```text
Uncaught (in promise) NotFoundError: Failed to execute 'insertBefore' on 'Node':
The node before which the new node is to be inserted is not a child of this node.
    at insert
    at processCommentNode
    at patch
    at ReactiveEffect.componentUpdateFn
```

由于该异常发生在组件 `patch` 中途，当前页面（如 `KeepAlive` 缓存下的主机管理页 `ViewAssetsHosts`）内部 VNode / `subTree` 处于半更新损坏状态。随后一旦触发路由切换（例如提交 Agent 任务自动跳转到 `/sys/automation/logs?job_id=...`），`RouterView` 与 `KeepAlive` 在停用/搬移该页面实例时继续连环抛出：

- `TypeError: Cannot read properties of null (reading 'emitsOptions')`
- `TypeError: Cannot read properties of null (reading 'subTree')`

最终表现为路由跳转后主内容区整屏空白。

## 最小复现条件

同时满足以下 3 个条件即 100% 必现（与网络时序、后端接口无关）：

1. `<a-modal>` 开启了 `destroyOnClose`（例如主机新增/编辑弹窗）。
2. 弹窗内包含绑定了 `:getPopupContainer="resolvePopupContainerByContext"` 的 `<a-select>`，且用户在关闭弹窗前**点击展开过**该下拉框（触发下拉 `Portal` 首次挂载）。
3. 关闭弹窗（`open` 从 `true` 变为 `false`）。

## 根因分析

### 1. Ant Design Vue 4 的 Modal DOM 层级

`vc-dialog` 渲染的真实 DOM 结构如下：

```html
<div class="ant-modal-wrap" role="dialog">
  <!-- Transition 的直接管理节点（n1） -->
  <div class="ant-modal" role="document">
    <div class="ant-modal-content">
      <div class="ant-modal-body">
        <!-- 触发器 a-select 位于此处 -->
      </div>
    </div>
  </div>
  <!-- ❌ 旧逻辑将 a-select 的下拉容器追加到了这里（成为 .ant-modal 的 nextSibling） -->
  <div><div class="ant-select-dropdown">...</div></div>
</div>
```

### 2. Vue 3.5 `patch` 卸载与锚点时序冲突

原先 `resolvePopupContainerByContext` 默认设置 `modalSelector = '.ant-modal-wrap'`。当用户展开下拉框时，`vc-trigger` 创建 `PortalWrapper` 容器 `<div>` 并执行 `modalWrap.appendChild(defaultContainer)`，使其成为 `<div class="ant-modal">` 的 **`nextSibling`**。

当 `open` 变为 `false` 且开启 `destroyOnClose` 时，`vc-dialog/Content.js` 将 `<Transition>` 的子节点从 `<div class="ant-modal">`（`n1`）切换为 `null`（注释占位节点 `n2`）。Vue `runtime-core` 的 `patch` 按以下顺序执行：

```mermaid
sequenceDiagram
    participant Patch as Vue patch(n1, Comment)
    participant Wrap as .ant-modal-wrap
    participant Select as a-select PortalWrapper

    Patch->>Wrap: 1. anchor = getNextHostNode(n1)<br/>取到 .ant-modal.nextSibling（即下拉容器 div）
    Patch->>Select: 2. unmount(n1) 递归卸载弹窗子树
    Select->>Wrap: 3. onBeforeUnmount -> modalWrap.removeChild(div)<br/>下拉容器已从 .ant-modal-wrap 移除！
    Patch->>Wrap: 4. processCommentNode -> modalWrap.insertBefore(comment, anchor)<br/>💥 anchor 已不是 modalWrap 子节点，抛出 NotFoundError
```

而未开启 `destroyOnClose` 时，`Content.js` 始终保留 `<div class="ant-modal">` 仅切换 `v-show`，不会走「卸载元素并替换为 Comment 节点（`processCommentNode`）」分支，因此不会报错。

## 排查误区警示

1. **表象位置滞后**：首次 `insertBefore` 可能发生在前一步保存主机关闭弹窗时，页面视觉上仍可点击，直到下一步路由跳转才触发 `emitsOptions` / `subTree` 白屏；不能只盯着跳转代码加 `nextTick` 或 `:after-close` 延迟。
2. **禁止给含弹层的弹窗盲目补 `destroy-on-close`**：在未解决挂载容器同级锚点问题前，给原本正常的弹窗增加 `destroyOnClose` 反而会扩大故障面。
3. **浅层单测盲区**：若单测 stub 了 `a-modal` / `a-select`，或未在关闭弹窗前实际触发下拉框展开（挂载 `Portal`），则无法复现该 DOM 锚点冲突。

## 最终修复与长期约束

1. **挂载点内移至 `.ant-modal-content`**（`fronted/src/util/popupContainer.js`）：
   - 将默认 `modalSelector` 从 `.ant-modal-wrap` 改为 `.ant-modal-content`。
   - `.ant-modal-content` 位于 `<div class="ant-modal">` **内部**，不会成为 `.ant-modal` 的相邻兄弟节点，`<div class="ant-modal">.nextSibling` 恒为 `null`，彻底消除 `destroyOnClose` 卸载时的锚点失效。
   - `.ant-modal-content` 自身具备 `position: relative`、`pointer-events: auto` 且无 `overflow` 裁剪（滚动裁剪在更内层的 `.ant-modal-body`），同时仍处于 `.ant-modal-wrap` 滚动层内，兼顾下拉定位、焦点陷阱与滚动跟随。
2. **`KeepAlive` 页面保持单元素根节点**：
   - 被 `<keep-alive>` 缓存的路由页面统一使用单个根元素包裹（如 `<div class="host-page-root">`），让缓存停用/激活只搬移单个根 DOM 节点，避免遍历多根 `Fragment` 子节点。
3. **回归守卫**：
   - `fronted/src/views/assets/host/index.spec.js` 保留真实 Ant Design `Modal(destroyOnClose)` + `Select` 展开 + 保存关闭 + `KeepAlive` 路由往返的集成回归用例。
