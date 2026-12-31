<script setup lang="ts">
import { customSource } from '../locations'
</script>
<template>
  <small v-if="customSource" class="location-source">归属地来源为自定义 API</small>
  <small v-else class="location-source">mosdns-x 使用 IP2Location.io 的 <a href="https://www.ip2location.io" target="_blank" rel="noopener noreferrer">IP 归属地服务</a></small>
</template>

<style scoped>
.location-source {display:block;margin:10px 0}
a {color:var(--blue);text-decoration:underline;text-underline-offset:2px}
</style>
