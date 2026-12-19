<script setup lang="ts">
import { computed } from 'vue'
import { ArrowRight, Database } from '@lucide/vue'
import type { StorageHealth } from '../api'
import { storageWarnings } from '../format'

const props = defineProps<{ storage?: StorageHealth; hideLink?: boolean }>()
const warnings = computed(() => storageWarnings(props.storage))
</script>
<template>
  <div v-if="warnings.length" class="notice warn" role="status">
    <Database />
    <div class="grow">{{ warnings.join(' ') }}</div>
    <a v-if="!hideLink" class="link" href="#settings">存储设置<ArrowRight :size="15" /></a>
  </div>
</template>
