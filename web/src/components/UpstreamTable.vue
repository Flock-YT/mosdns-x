<script setup lang="ts">
import { ArrowDown } from '@lucide/vue'
import type { UpstreamRow } from '../api'
import { ms, num } from '../format'
import { failureRate } from '../ranking'

defineProps<{ rows: (UpstreamRow & { rank: number })[]; total: number }>()
</script>
<template>
  <div class="upstream-list">
    <div class="line labels">
      <span>排名</span><span>上游地址</span><span>请求次数 <ArrowDown :size="13"/></span>
      <span title="失败次数除以成功与失败次数之和，主动取消不参与计算">失败率</span>
      <span title="仅计算成功请求">平均延迟</span>
    </div>
    <div v-for="row in rows" :key="row.name" class="line item">
      <span class="position">{{ String(row.rank).padStart(2, '0') }}</span>
      <div class="address">
        <span class="wrap">{{ row.name }}</span>
        <div class="track" aria-hidden="true"><i :style="{width: (total ? 100 * row.count / total : 0) + '%'}"/></div>
      </div>
      <b class="count">{{ num(row.count) }}<small> 次</small></b>
      <span class="rate"><small>失败率 </small>{{ failureRate(row) }}</span>
      <span class="latency"><small>平均延迟 </small>{{ row.success ? ms(row.avgMs) + ' ms' : '—' }}</span>
    </div>
  </div>
</template>
<style scoped>
.upstream-list {container-type:inline-size;font-variant-numeric:tabular-nums}
.line {display:grid;grid-template-columns:36px minmax(0,1fr) minmax(108px,15%) minmax(72px,13%) minmax(94px,15%);gap:clamp(8px,2cqw,28px);align-items:center;text-align:right}
.line > :first-child {text-align:center}
.line > :nth-child(2) {text-align:left}
.labels {color:var(--dim);font-size:12px;min-height:32px}
.labels svg {vertical-align:-2px}
.item {min-height:58px;padding-block:10px}
.item + .item {border-top:1px solid var(--line)}
.position {color:var(--blue);font:600 13px ui-monospace,monospace}
.address {min-width:0;font-weight:530}
.track {margin-top:6px}
.track i {min-width:2px}
.item small {display:none}
@container (max-width:560px) {
  .labels {display:none}
  .item {grid-template-columns:21px minmax(0,1fr) auto;gap:6px 9px;font-size:13px}
  .position {grid-row:1/3;align-self:start;margin-top:3px}
  .count {white-space:nowrap}
  .item small {display:inline;font-weight:400}
  .rate {text-align:left;grid-column:2}
  .latency {grid-column:3}
}
@container (max-width:300px) {
  .position {grid-row:1/4}
  .address {grid-column:2/4}
  .count {grid-column:2/4;text-align:left}
  .rate,.latency {font-size:12px}
}
</style>
