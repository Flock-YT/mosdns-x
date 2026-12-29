<script setup lang="ts">
import { defineAsyncComponent, computed, ref } from 'vue'
import { ChartSpline, Layers, CalendarRange } from '@lucide/vue'
import { summary, selectedServer } from '../state'
import { session } from '../api'
import { num, percent, period } from '../format'
import Empty from '../components/Empty.vue'

const Trend = defineAsyncComponent(() => import('../components/Trend.vue'))
const data = computed(() => summary.value!)
const kind = ref<'total'|'failed'>('total')
const distributions = {types:'查询类型', rcodes:'响应码', protocols:'接入协议'}
const heat = computed(() => {
  const days = Array.from({length:7},()=>Array(24).fill(0) as number[])
  for(const cell of data.value.heatmap) days[(cell.day+6)%7][cell.hour]=cell.count
  return days
})
const max = computed(() => Math.max(...data.value.heatmap.map(t=>t.count),1))
const active = ref('')
const focused = ref(0)
function move(event: KeyboardEvent, slot:number) {
  const delta = {ArrowLeft:-1,ArrowRight:1,ArrowUp:-24,ArrowDown:24}[event.key]
  if (!delta) return
  event.preventDefault()
  const next = (slot+delta+168)%168
  const target = event.currentTarget as HTMLButtonElement
  target.closest('.hours')?.querySelectorAll('button')[next]?.focus()
}
function cellText(day: number,hour: number,n:number) { return '周'+'一二三四五六日'[day]+' '+hour+' 时 · '+num(n)+' 次' }
function inspect(k: string) { active.value = k }
</script>
<template>
  <div class="stack">
    <section class="panel">
      <div class="panel-title split">
        <div class="row"><ChartSpline /><h2>查询趋势</h2>
          <span class="small" v-if="data.trend.length>1">每 {{ period(data.trend[1].time-data.trend[0].time) }}</span>
        </div>
        <div class="picker">
          <button :aria-pressed="kind==='total'" @click="kind='total'">查询 {{ num(data.total) }}</button>
          <button :aria-pressed="kind==='failed'" @click="kind='failed'">失败 {{ num(data.failed) }}</button>
        </div>
      </div>
      <Trend v-if="data.total" :data="data.trend" :kind="kind" />
      <Empty v-else title="当前时段暂无查询" />
    </section>
    <section class="panel">
      <div class="panel-title split">
        <div class="row"><CalendarRange /><h2>访问热力图</h2></div><span class="small">服务器时区</span>
      </div>
      <div class="hours">
        <div class="slots axis"><small/><small v-for="h in 24" :key="h">{{ (h-1)%3===0 ? h-1 : '' }}</small></div>
        <div class="slots" v-for="(day,i) in heat" :key="i">
          <small>周{{ '一二三四五六日'[i] }}</small>
          <button v-for="(n,j) in day" :key="j" :aria-label="cellText(i,j,n)" :title="cellText(i,j,n)"
             :tabindex="focused===i*24+j ? 0 : -1" @keydown="move($event,i*24+j)"
            @focus="focused=i*24+j;inspect(cellText(i,j,n))" @mouseenter="inspect(cellText(i,j,n))" @click="inspect(cellText(i,j,n))"
            :style="{backgroundColor:n?'color-mix(in srgb, var(--accent) '+(20+80*Math.sqrt(n/max))+'%,var(--bg))':'var(--bg)'}" />
        </div>
      </div>
      <div class="split small caption"><span aria-live="polite">{{ active }}</span><span class="row">少<i/>多</span></div>
    </section>
    <div class="grid dist">
      <section v-for="(label,k) in distributions" :key="k" class="panel">
        <h2 class="panel-title">{{ label }}</h2>
        <div v-for="r of data[k]" :key="r.name" class="bar">
          <div class="row"><b class="wrap">{{ r.name }}</b><span class="push">{{ num(r.count) }}</span><small>{{ percent(r.count,data.total) }}</small></div>
          <div class="track" :class="{mint:k==='protocols',red:k==='rcodes'&&r.name==='SERVFAIL'}"><i :style="{width:100*r.count/data.total+'%'}"/></div>
        </div>
        <small v-if="!data[k].length">暂无数据</small>
        <small v-else-if="k==='protocols' && session?.listeners.some(l=>l.service==='dns' && l.reverseProxy && (!selectedServer || selectedServer===l.serverId))">HTTP 回源时按代理上报的客户端协议统计，版本不明时记为 DoH。</small>
      </section>
    </div>
    <section class="panel">
      <div class="panel-title split"><div class="row"><Layers/><h2>缓存命中率</h2></div><span class="small">全局</span></div>
      <div v-for="c in data.caches" :key="c.name" class="bar">
        <div class="split"><b class="wrap">{{ c.name }}</b><strong>{{ percent(c.hits,c.queries) }}</strong></div>
        <div class="track mint"><i :style="{width:c.queries ? 100*c.hits/c.queries+'%' : '0'}"/></div>
        <small>调用 {{ num(c.queries) }} · 命中 {{ num(c.hits) }}（含过期命中 {{ num(c.lazyHits) }}）</small>
      </div>
      <p v-if="!data.caches.length">暂无缓存调用</p>
    </section>
  </div>
</template>
<style scoped>
.dist {grid-template-columns:repeat(auto-fit,minmax(min(230px,100%),1fr))}
.bar + .bar {margin-top:15px}
.track {margin:7px 0}
.hours {display:grid;gap:4px}
.slots {display:grid;grid-template-columns:34px repeat(24,minmax(0,1fr));gap:4px;align-items:center}
.slots button {height:22px;border-radius:5px}
.slots button:hover {box-shadow:0 0 0 1px var(--blue)}
.caption {margin-top:12px}
.caption i {width:76px;height:8px;border-radius:4px;background:linear-gradient(90deg,var(--bg),var(--accent))}
@media(max-width:620px) {
 .slots{grid-template-columns:28px repeat(24,minmax(0,1fr));gap:2px}
 .slots button{border-radius:3px;height:28px}
 .slots small{font-size:10px}
}
</style>
