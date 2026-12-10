<template>
  <a-space :size="6" @click.stop @keydown.enter.stop @keydown.space.stop>
    <a-tooltip title="上移" placement="top">
      <a-button size="small" aria-label="上移" :disabled="disableUp" @click="$emit('move', -1)">
        <FontAwesomeIcon :icon="['fas', 'arrow-up']" />
      </a-button>
    </a-tooltip>
    <a-tooltip title="下移" placement="top">
      <a-button size="small" aria-label="下移" :disabled="disableDown" @click="$emit('move', 1)">
        <FontAwesomeIcon :icon="['fas', 'arrow-down']" />
      </a-button>
    </a-tooltip>
  </a-space>
</template>

<script setup>
defineProps({ disableUp: Boolean, disableDown: Boolean })
defineEmits(['move'])
</script>
