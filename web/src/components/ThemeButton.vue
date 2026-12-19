<script setup lang="ts">
import { Sun, Moon } from '@lucide/vue'
import { dark, toggleTheme } from '../theme'
</script>
<template>
  <button class="icon-btn" type="button" :aria-label="dark ? '切换到浅色' : '切换到深色'"
    :title="dark ? '切换到浅色' : '切换到深色'" @click="toggleTheme">
    <Sun v-if="dark" /><Moon v-else />
  </button>
</template>
