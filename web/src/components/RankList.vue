<script setup lang="ts">
import { computed } from 'vue'
import { ChevronRight, Check, ArrowUpRight, ChartNoAxesColumn } from '@lucide/vue'
import type { Row } from '../api'
import { userName, selectUser, selectDomain, selectedUser, selectedDomain } from '../state'
import { num } from '../format'
import UserIcon from './UserIcon.vue'
import Empty from './Empty.vue'

const props = defineProps<{ kind:'users'|'domains'; rows: Row[]; total:number; limit:number }>()
const isUser = computed(() => props.kind === 'users')
const denominator = computed(() => isUser.value ? props.rows.reduce((sum, row) => sum + row.count, 0) : props.total)
const selected = computed(()=>isUser.value?selectedUser.value:selectedDomain.value)
const title = computed(() => isUser.value ? '用户排行' : '域名排行')
function choose(name:string) {
  if(isUser.value) selectUser(name)
  else selectDomain(name)
}
</script>
<template>
  <section class="panel ranks">
    <div class="split heading"><h2>{{ title }}</h2>
      <a class="link" :href="isUser ? '#ranking' : '#ranking/domains'" :aria-label="'查看全部'+title">查看全部 <ArrowUpRight :size="15" /></a>
    </div>
    <div v-if="rows.length" class="rank-list">
      <button v-for="(entry,i) of rows.slice(0,limit)" :key="entry.name" class="rank" :aria-pressed="selected===entry.name" @click="choose(entry.name)">
        <UserIcon v-if="isUser" :name="userName(entry.name)" />
        <span v-else class="index">{{ String(i+1).padStart(2,'0') }}</span>
        <span class="grow">
          <span class="row">
            <span class="grow wrap">{{ isUser ? userName(entry.name) : entry.name }}</span>
            <b>{{ num(entry.count) }}</b>
          </span>
          <span class="track" :class="{mint:!isUser}"><i :style="{ width: (denominator?100*entry.count/denominator:0)+'%' }"></i></span>
        </span>
        <Check v-if="selected===entry.name" :size="16"/><ChevronRight v-else :size="16" />
      </button>
    </div>
    <Empty v-else :icon="ChartNoAxesColumn" title="暂无排行数据" />
  </section>
</template>
<style scoped>
.ranks {padding:var(--pad) calc(var(--pad) - 10px) calc(var(--pad) - 8px)}
.heading {margin:0 10px 15px}
.rank-list {display:grid;gap:1px}
.rank {display:flex;align-items:center;gap:13px;border-radius:12px;text-align:left;padding:11px 10px;width:100%;min-width:0}
.rank:hover,.rank[aria-pressed=true] {background:var(--wash)}
.rank[aria-pressed=true]{color:var(--blue)}
.rank[aria-pressed=true] .tile{background:var(--paper)}
.rank > svg:last-child {color:var(--dim)}
.rank .row {font-weight:530;gap:6px;line-height:1.3}
.rank b {font-size:14px}
.index {display:inline-grid;place-items:center;font:600 13px/1 ui-monospace,monospace;color:var(--teal);width:24px;height:37px}
.track {display:block;margin-top:7px}
@media(max-width:500px){.rank{gap:7px;font-size:13px}.rank b{font-size:13px}}
</style>
