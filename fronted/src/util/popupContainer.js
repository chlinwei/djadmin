export function resolvePopupContainerByContext(triggerNode, options = {}) {
  const {
    // 挂载到 .ant-modal-content 而非外层 .ant-modal-wrap：避免下拉 Teleport 容器成为
    // Transition 子节点 .ant-modal 的相邻兄弟，导致 destroyOnClose 关闭卸载时破坏 Vue patch 锚点触发 insertBefore 报错。
    modalSelector = '.ant-modal-content',
    drawerSelector = '.ant-drawer-content-wrapper',
    fallback = document.body,
  } = options

  if (triggerNode && typeof triggerNode.closest === 'function') {
    if (modalSelector) {
      const modalContent = triggerNode.closest(modalSelector)
      if (modalContent && document.body.contains(modalContent)) {
        return modalContent
      }
    }

    if (drawerSelector) {
      const drawerWrap = triggerNode.closest(drawerSelector)
      if (drawerWrap && document.body.contains(drawerWrap)) {
        return drawerWrap
      }
    }
  }

  return fallback
}
