<template>
  <HostAuditEvents :host-id="hostId" combined />
</template>

<script setup>
import HostAuditEvents from './events.vue'

defineProps({ hostId: { type: String, required: true } })
</script>
