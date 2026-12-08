<template>
  <router-link v-if="canView" to="/monitor/logging/collectors">前往 Filebeat 主机配置</router-link>
</template>

<script setup>
import { computed } from 'vue'
import { checkPermission } from '@/directives/permission/permission'

const canView = computed(() => checkPermission('monitor:view') && checkPermission('monitor:log_collect:view'))
</script>
