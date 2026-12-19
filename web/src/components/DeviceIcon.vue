<script setup lang="ts">
import { computed } from 'vue'
import { Laptop, Smartphone, Tablet, Tv, Server, Router, MonitorSmartphone } from '@lucide/vue'
const props = defineProps<{name: string}>()
const icon = computed(() => {
  const text = props.name
  if (/手机|phone|安卓|Android|Pixel/i.test(text)) return [Smartphone, '']
  if (/电脑|Mac|Windows|PC|笔记本|laptop/i.test(text)) return [Laptop, 'mint']
  if (/电视|tv/i.test(text)) return [Tv, 'sand']
  if (/平板|pad/i.test(text)) return [Tablet, 'violet']
  if (/路由|router|openwrt/i.test(text)) return [Router, 'mint']
  if (/nas|server|服务器/i.test(text)) return [Server, 'violet']
  return [MonitorSmartphone, '']
})
</script>
<template>
  <span class="tile" :class="icon[1]"><component :is="icon[0]" :size="19" /></span>
</template>
