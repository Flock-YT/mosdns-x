<script setup lang="ts">
import { UserRound } from '@lucide/vue'
const props = defineProps<{name: string}>()
const colors = ['', 'mint', 'sand', 'violet']
</script>
<template>
  <span class="tile" :class="colors[props.name.charCodeAt(0) % colors.length]"><UserRound :size="19" /></span>
</template>
