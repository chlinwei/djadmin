# 前端多标签页与 KeepAlive 缓存

> 适用范围：`fronted/src/layout/`、`fronted/src/router/index.js`、`fronted/src/store/index.js` 的多标签页浏览与页面缓存逻辑。

## Vue 运行时与弹层

前端使用 Vue `^3.5.45`，锁文件固定当前安装版本为 `3.5.45`；`@vue/runtime-core`、
`@vue/runtime-dom`、编译器和服务端渲染器保持同版本，Ant Design Vue 为 `4.2.6`。
升级通过 npm 更新依赖及锁文件，不手改 `node_modules`，不禁用页面缓存或全局改写弹层容器。

Vue 3.5.13 存在 [Teleport 热更新缺陷 #12816](https://github.com/vuejs/core/issues/12816)：
弹层内响应式更新后再热更新插槽，嵌套静态节点引用可能丢失，触发 `__vnode` 空引用。
该缺陷在 3.5.14 修复；`teleportHmr.spec.js` 覆盖这一更新顺序，验证插槽内容确实更新，
而不只检查异常是否被捕获。应用弹窗回归同时覆盖真实下拉框打开、缓存页切换、关闭重开和选项选择。

依赖升级后须重启 Vite 并完整刷新浏览器，使预构建依赖和旧 KeepAlive 实例同时失效；
仅组件热更新不能修复已损坏的浏览器内存状态。

## 数据流

1. 菜单点击 / 路由变化 → `store.state.tabs` 记录 `{title, key}`，`key` 为路由 `fullPath`（可能带 query）。
   服务树 `/assets/service-tree/index` 与日志中心 `/monitor/logging/center` 按页面路径复用各自已有标签，并更新为最新完整链接，
   避免用 query 保存选中节点与页签时不断新增标签；其他页面仍按完整地址区分。
2. `layout/index.vue` 的 `tab_includes` 计算 `KeepAlive` 的 `include` 名单。
3. `layout/tabs/index.vue` 渲染标签，关闭标签时提交 `remove_tab` / `close_all_tabs`，并由 `activeKey` 的 watcher 触发 `router.push`。
4. 路由组件（所有 `views/**` 页面）由 `router/index.js` 的 `stampKeepAliveNames` / `withKeepAliveName` 在懒加载解析后盖上按路由定义路径生成的唯一 `name`，即 `keepAliveNameOf(route.path)`。

路由变化已经到达目标完整地址时，`activeKey` 的 watcher 不再发起重复导航；
用户主动切换到其他标签时才 push 对应地址。

标签栏「关闭全部」的提示在按钮下方右对齐，停留片刻才显示，且不拦截鼠标事件，避免挡住上方头像菜单。按钮仍关闭其他标签并返回首页。

## 关键决策

- **唯一组件名**：项目几乎全是 `index.vue` 且未声明 `name`，Vue 会把它们推断成同名 `index`，导致关闭一个标签连带剪掉其他页面缓存。必须按路由路径盖唯一名（`view_<path 归一化>`），使缓存项与 `include` 一一对应。
- **别名归一（关键）**：`alias` 路由在 vue-router 中会生成独立 record，`record.path` 是别名，但它与原名路由共享同一个组件对象，组件名是按原 `route.path` 盖的。取缓存名必须用 `keepAliveNameOfRecord(record)`（内部走 `record.aliasOf.path || record.path`）归一，否则别名页面的 `include` 名与组件名对不上，页面不缓存或已有缓存被提前释放。
- **`include` 组成**：`include = 当前路由缓存名 + 所有标签页缓存名`。`tab.key` 存的是 `fullPath`，取缓存名前先 `router.resolve(path).matched` 解析到路由记录再按上一条归一。
- **缓存名单更新**：`include` 由 computed 直接返回名单，不另存数组引用。Vue 在名单变化后重新筛选缓存，只剔除不再匹配的项；数组引用变化不等于缓存实例被卸载。
- **主机统计开发热更新**：该页面在组件定义中声明与路由一致的 `view_assets_hosts_statistics`。Vue 热更新会用新定义覆盖组件选项，页面不依赖只在路由加载时写入的名称来维持缓存资格。环境和分组下拉不使用虚拟滚动。
- **关闭当前/全部标签的顺序**：`remove_tab` / `close_all_tabs` 会先于 `router.push` 生效。此时当前路由仍是旧页面，`include` 继续包含当前路由缓存名，等导航完成后再释放其缓存资格。

`layout/index.spec.js` 使用真实 RouterView 和 KeepAlive 验证名单重算、往返切换、关闭非当前标签、关闭全部标签和带 query/hash 的别名标签，检查页面状态保留及实际卸载时机。

## 失败语义

`include` 与组件名不匹配会导致页面不缓存或已有缓存被释放；这是缓存资格问题，不能据此断言 Vue 会产生空节点。以下异常需要结合复现步骤和调用栈定位：

- `Cannot read properties of null (reading 'parentNode')`
- `Cannot set properties of null (setting '__vnode')`（`patchElement`）
- `Cannot read properties of null (reading 'type' / 'emitsOptions')`（`shouldUpdateComponent`）

均可能伴随 `Unhandled error during execution of component update`。这些堆栈不唯一对应缓存名问题：
应区分路由缓存名不匹配、弹层锚点生命周期冲突和 Vue 热更新缺陷，不能仅凭 `__vnode` 或
`insertBefore` 错误归因于 `KeepAlive` 或 `getPopupContainer`。

`util/popupContainer.js` 的 `resolvePopupContainerByContext` 在 Modal 内默认将下拉弹层挂载到 `.ant-modal-content` 而非 `.ant-modal-wrap`：`.ant-modal-wrap` 下 `.ant-modal` 是 `Transition` 的直接子节点，若将 `a-select` 的 `Teleport` 容器追加为 `.ant-modal` 的相邻兄弟，`destroyOnClose` 关闭卸载时子组件会移除该容器，导致 Vue `patch` 预先取到的插入锚点失效并抛出 `insertBefore` 异常（完整复盘见 [BUG_MODAL_SELECT_INSERTBEFORE.md](../plans/BUG_MODAL_SELECT_INSERTBEFORE.md)）。

## 与虚拟滚动（rc-virtual-list）的冲突（2026-09-21）

被 KeepAlive 缓存的页面里，ant-design-vue 4.2.6 的虚拟滚动组件（`a-tree` / `a-select` /
`a-tree-select` 的 `virtual`）存在两个与缓存生命周期相关的上游问题：

- **失活→激活后列表顶部整块空白**：`a-tree` 长时间挂载，页面失活时容器高度变 0，激活后
  rc-virtual-list 内部 `scrollTop`/偏移未复位，从中间下标开始渲染，前面留出空白。
  已在所有资产页共用的 `ServiceTree.vue` 上以 `:virtual="false"` 修复（保留 `:height` 做固定高度滚动）。
- **`ScrollBar` 卸载竞态**：`vc-virtual-list/ScrollBar.js` 的 `beforeUnmount → removeEvents`
  读 `scrollbarRef.current` 未做空判断，缓存实例被 `pruneCache` 卸载时可能抛
  `Cannot read properties of null (reading 'removeEventListener')`。`userCenter` 时区下拉即因此禁用虚拟。

**约定**：凡是选项数量有界（固定枚举、项目 / 环境 / 模板 / 角色 / 用户组 / 菜单等，量级数十到数百）
的 `a-select` / `a-tree-select`，统一加 `:virtual="false"` 规避上述问题；**真·大数据量**
（全部主机 / 全部部署实例 / 全部用户等可能上千项）保留虚拟滚动，避免一次性渲染导致卡顿。
`a-tree` 只有显式传 `:height` 才会启用虚拟滚动（`vc-virtual-list` 要求 `height`），因此不带
`:height` 的树本就不受影响；带 `:height` 的树按上一条禁用。

## 侧边菜单滚动与内容视口（2026-09-21）

`layout/index.vue` 的左侧 `a-layout-sider` 被约束为 `height: 100vh` + `position: fixed; top: 0; left: 0` +
`overflow: hidden`，仅内部 `.ant-layout-sider-children` 使用 `overflow-y: auto` 滚动。

- **问题**：菜单项多/默认展开的目录多时，未约束的 sider 会把整个文档撑高，滚动的是 window。要够到靠下的
  菜单项必须先把 window 滚到底；点完菜单项后 window 滚动位置不变，而右侧内容在文档顶部，于是视口停在
  底部，必须手动往上滚才能看到内容。
- **约定**：菜单再高也只占一个视口高度、在自己的区域内滚动，**不允许把整个文档撑高**。右侧内容仍沿用
  window 滚动（大量页面用 `height: calc(100vh - X)` 自算高度，改成内容区独立滚动会双滚动/高度错乱）。
- 外壳保持完整视口高度与深色背景，不参与滚动；保留 Ant Design 为折叠按钮预留的底部 padding，
  内容区在剩余高度内独立滚动，避免底部预留区随菜单滚动形成空白，确保末项不被按钮遮挡。
- 侧栏固定在视口，不使用受父容器底部约束的 sticky：右侧图表等内容溢出布局高度时，滚动 window
  也不能把侧栏带离视口。主区域通过左外边距让出侧栏宽度（展开 200px、折叠 80px），随折叠状态同步更新。
- 折叠 trigger 使用 Ant Design 的 `position: fixed`，固定在视口底部；展开和折叠使用同一套滚动规则，
  右侧内容高度不影响侧栏背景与菜单滚动范围。

## 维护约定

- 新增页面无需声明 `name`，缓存名由路由自动生成；不要手写 `include`。
- 新增加路由时确保走 `stampKeepAliveNames`（静态表）或 `withKeepAliveName`（动态菜单路由），否则缓存名与 `include` 不匹配，页面不会被缓存。
- 新增/修改 `a-select` / `a-tree-select` 时按上一节判断是否需要 `:virtual="false"`。
