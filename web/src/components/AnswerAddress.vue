<script setup lang="ts">
import { Eye, EyeOff, LoaderCircle } from '@lucide/vue'
import { customSource, useAnswerLocation } from '../locations'

const props = defineProps<{ ip: string }>()
const { pending, label, unavailable, toggle } = useAnswerLocation(props.ip)
</script>
<template>
  <div class="answer">
    <div class="address">
      <code>{{ ip }}</code>
      <button type="button" :title="label ? '收起归属地' : customSource ? '查询归属地 · 自定义 API' : '查询归属地 · IP2Location.io'"
              :aria-label="(label ? '收起' : '查询') + ip + ' 的归属地'"
              :aria-expanded="!!label" :aria-busy="pending" @click="toggle">
        <LoaderCircle v-if="pending" class="spin" :size="15"/>
        <EyeOff v-else-if="label" :size="16"/>
        <Eye v-else :size="16"/>
      </button>
    </div>
    <small role="status" v-if="label || unavailable">
      <template v-if="label">{{ label }} · <span v-if="customSource">自定义 API</span>
        <a v-else href="https://www.ip2location.io" target="_blank" rel="noopener noreferrer">IP2Location.io</a>
      </template>
      <template v-else>暂无归属地，可点击重试</template>
    </small>
  </div>
</template>
<style scoped>
.answer {min-width:0}
.address {display:flex;align-items:center;gap:4px}
button {display:grid;place-items:center;width:28px;height:28px;flex:none;border-radius:8px;color:var(--blue)}
button:hover,button[aria-expanded=true] {background:var(--wash)}
small:not(:empty) {display:block;overflow-wrap:anywhere;line-height:1.5;margin:2px 0 5px}
@media (pointer:coarse){button {width:36px;height:36px}}
</style>
