<script setup lang="ts">
import { Server, ChevronDown } from '@lucide/vue'
import { servers } from '../state'
const selection = defineModel<string>({ required: true })
defineProps<{ label?: string }>()
</script>

<template>
  <div v-if="servers.length" class="server-select">
    <Server :size="15" aria-hidden="true"/>
    <select v-model="selection" :aria-label="label || '服务筛选'" :title="servers.find(s => s.serverId === selection)?.name || '总数据'">
      <option v-if="servers.length > 1" value="">总数据</option>
      <option v-for="s in servers" :key="s.serverId" :value="s.serverId">{{ s.name }}</option>
    </select>
    <ChevronDown :size="15" aria-hidden="true"/>
  </div>
</template>

<style scoped>
.server-select{position:relative;display:inline-flex;align-items:center;max-width:100%;min-width:0;color:var(--blue)}
.server-select svg{position:absolute;left:12px;pointer-events:none}
.server-select svg:last-child{left:auto;right:10px}
select{appearance:none;min-width:114px;max-width:min(220px,100%);padding:8px 32px 8px 35px;min-height:36px;font-weight:600;text-overflow:ellipsis;box-shadow:var(--shadow)}
select:hover{border-color:var(--blue)}
@media(max-width:700px){select{min-height:40px;max-width:min(180px,100%);font-size:14px}}
</style>
