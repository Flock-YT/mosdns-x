<script setup lang="ts">
import { SearchX } from '@lucide/vue'
import type { Component } from 'vue'
defineProps<{ title: string; hint?: string; icon?: Component }>()
</script>
<template>
  <div class="empty">
    <span class="tile"><component :is="icon || SearchX" :size="22" /></span>
    <strong>{{ title }}</strong>
    <p v-if="hint">{{ hint }}</p>
    <slot />
  </div>
</template>
<style scoped>
.empty { padding: 30px 16px; display: grid; gap: 8px; justify-items: center; text-align: center; align-content: center; min-height: 180px; }
.tile { width: 46px; height: 46px; border-radius: 16px; margin-bottom: 4px; }
p { font-size: 13px; max-width: 38em }
</style>
