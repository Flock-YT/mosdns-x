<script setup lang="ts">
import { defineAsyncComponent, computed } from 'vue'
import { ArrowRight, Activity, Clock3, MonitorSmartphone, ShieldX, CircleGauge, Timer, TriangleAlert, ArrowUpRight, Zap, Plus } from '@lucide/vue'
import RankList from '../components/RankList.vue'
import { summary, clients, showWizard, filtered, interval, setCustom, go, selectedClient, selectedDomain, clientName, selectClient } from '../state'
import { num, short, period, ms, percent, span } from '../format'
const Trend = defineAsyncComponent(() => import('../components/Trend.vue'))
const data = computed(() => summary.value!)
const peak = computed(() => {
  const points = data.value.trend
  if(!points.length || !data.value.total) return
  const index = points.reduce((i,p,j)=>p.total > points[i].total ? j : i, 0)
  const from = Math.max(interval.value.from, points[index].time)
  const to = Math.min(interval.value.to, points[index+1]?.time || interval.value.to)
  if(to <= from) return
  return { from,to,count:points[index].total }
})
const zoom = computed(() => peak.value && data.value.trend.length>1 && !selectedClient.value && !selectedDomain.value)
const speed = computed(() => {
  const elapsed = Math.max(1, Math.min(interval.value.to, Date.now()/1000)-(data.value.trend[0]?.time ?? interval.value.from))
  const qps = data.value.total/elapsed
  return qps && qps<0.01 ? '< 0.01' : num(+qps.toFixed(2))
})
function inspect() {
  if (peak.value && zoom.value) setCustom(peak.value.from,peak.value.to,true)
  else go('logs')
}
</script>
<template>
  <div class="stack">
    <div class="hero">
      <div class="stage">
        <div class="intro">
          <span class="row"><Activity /> DNS 查询量</span>
          <div class="total" :title="num(data.total)">{{ short(data.total) }}<small>次</small></div>
          <template v-if="peak">
            <div class="faded">峰值 {{ num(peak.count) }} 次 / {{ period(peak.to-peak.from) }}</div>
            <button class="btn" @click="inspect">{{ zoom ? '分析峰值' : '查看日志' }} <ArrowRight /></button>
          </template>
          <template v-else>
            <div class="faded">{{ !clients.length ? '白名单为空，仅允许已授权的请求' : '当前时段没有匹配的查询' }}</div>
            <button v-if="!clients.length" class="btn" @click="showWizard=true"><Plus />添加第一台设备</button>
            <a v-else class="btn" href="#clients">检查客户端<ArrowRight /></a>
          </template>
        </div>
        <Trend v-if="peak" :data="data.trend" kind="total" hero />
        <div v-else class="start">
          <div class="target"><MonitorSmartphone :size="35"/></div>
          <strong>{{ !clients.length?'从一条专属链接开始':'等待授权查询' }}</strong>
          <span class="faded">{{ !clients.length ? '命名设备　→　配置加密 DNS　→　验证接入' : '检查设备的加密 DNS 链接或调整筛选条件' }}</span>
        </div>
      </div>
      <div class="metrics">
        <div><MonitorSmartphone/><span>活跃客户端</span><b>{{ num(data.active) }}<small>台</small></b></div>
        <div><Clock3/><span>平均耗时</span><b>{{ data.total ? ms(data.avgMs) : '—' }}<small>ms</small></b></div>
        <a href="#security"><ShieldX/><span>{{ filtered?'全局拒绝':'授权拒绝' }}</span><b>{{ short(data.rejected) }}<small>次</small></b></a>
      </div>
    </div>
    <div v-if="peak" class="insight cluster" aria-live="polite">
      <Zap />
      <div class="grow wrap">
        <template v-if="selectedClient && data.domains.length"><strong>{{ clientName(selectedClient) }}</strong> 查询最多的是 <strong>{{ data.domains[0].name }}</strong>，占 {{ percent(data.domains[0].count, data.total) }}。</template>
        <template v-else-if="data.clients.length">
          <strong>{{ span(peak.from,peak.to) }}</strong> 请求量最高。当前范围内
          <button class="link wrap" @click="selectClient(data.clients[0].name)">{{ clientName(data.clients[0].name) }}</button>
          占 {{ percent(data.clients[0].count, data.total) }}，点选查看请求域名。
        </template>
      </div>
      <a class="link" href="#analysis">流量分析<ArrowUpRight :size="15"/></a>
    </div>
    <div class="grid two">
      <RankList kind="clients" :rows="data.clients" :total="data.total" :limit="5"/>
      <RankList kind="domains" :rows="data.domains" :total="data.total" :limit="5"/>
    </div>
    <div class="grid more">
      <a class="panel row" href="#analysis"><span class="tile mint"><Activity/></span><div><small>全局近 10 秒 QPS</small><h2>{{ num(data.liveQps ?? 0) }}</h2></div></a>
      <a class="panel row" href="#analysis"><span class="tile"><CircleGauge/></span><div><small>时段平均 QPS</small><h2>{{ speed }}</h2></div><ArrowUpRight class="push"/></a>
      <a class="panel row" href="#logs"><span class="tile violet"><Timer/></span><div><small>P95 解析耗时</small><h2>{{ data.total ? ms(data.p95Ms) + ' ms' : '—' }}</h2></div><ArrowUpRight class="push"/></a>
      <a class="panel row" href="#ranking/failures"><span class="tile sand"><TriangleAlert/></span><div><small>解析失败率</small><h2>{{ percent(data.failed,data.total) }}</h2></div><ArrowUpRight class="push"/></a>
    </div>
  </div>
</template>
<style scoped>
.hero{isolation:isolate;position:relative;color:white;background:radial-gradient(ellipse at 67% 2%,#214399,transparent 66%),linear-gradient(107deg,#0e1c3a 1%,#142758 66%,#15355f 100%);border-radius:22px;overflow:hidden;box-shadow:0 8px 18px #0f245717}
.hero::before{content:"";position:absolute;inset:0;z-index:-1;background:radial-gradient(#b1d1ff41 .7px,transparent .9px) 0 0 / 7px 7px;mask-image:linear-gradient(120deg,transparent 12%,#000 30%,transparent 55%,transparent 82%,#000 100%);opacity:.68}
.stage{display:grid;grid-template-columns:minmax(210px,28%) minmax(0,1fr);align-items:center;padding:clamp(23px,2vw,34px);gap:15px}
.intro{min-width:0}
.intro span,.faded,.metrics span,.hero small{color:#d1defd}
.total{font-size:clamp(39px,4vw,64px);font-weight:630;letter-spacing:-1.8px;line-height:1.15;margin:10px 0 8px}
.hero small{font-size:13px;letter-spacing:0;margin-left:6px;font-weight:450}
.faded{font-size:13px}
.intro .btn{font-weight:630;background:var(--mint);border:0;color:#092b37;gap:14px;margin-top:22px;padding:10px 15px}
.intro .btn:hover{background:#b5fff0}
.metrics{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));padding:19px 0;background:#020c261f;border-top:1px solid #deeaff23}
.metrics > *{display:flex;align-items:center;justify-content:center;gap:10px;padding:0 7px;line-height:1.35}
.metrics > *+* {border-left:1px solid #e3ebff30}
.metrics b{font-size:20px;letter-spacing:-.25px;white-space:nowrap}
.metrics span {font-size:13px}
.metrics svg{color:#9fc5ff}
.metrics a svg{color:#ffc68e}
.metrics a:hover b{color:var(--mint)}
.start {display:grid;gap:11px;text-align:center;justify-items:center;align-content:center;min-height:212px}
.target {width:68px;height:68px;display:grid;place-items:center;color:var(--mint);border-radius:50%;background:#52f6d328;box-shadow:0 0 0 12px #76efd414,0 0 0 28px #76efd40a;margin-bottom:19px}
.start strong{font-size:19px;color:white}
.insight {font-size:13px;color:var(--dim);padding-inline:5px}
.insight > svg {color:var(--blue)}
.more {grid-template-columns:repeat(4,minmax(0,1fr))}
.more a {padding-block:17px}
.more a:hover{transform:translateY(-2px);box-shadow:0 6px 20px #3b529314}
.more h2 {font-size:20px;margin-top:2px}
.more .push {color:var(--dim)}
@media(max-width:1100px){
 .more {grid-template-columns:repeat(2,minmax(0,1fr))}
 .stage{padding:20px;grid-template-columns:183px minmax(0,1fr)}
 .metrics > *{gap:6px}
 .metrics b{font-size:18px}
 .metrics span{font-size:12px}
 .more .push {display:none}
}
@media(max-width:740px){
 .stage{grid-template-columns:minmax(0,1fr);gap:6px;padding:19px 16px 12px}
 .intro{display:grid;grid-template-columns:minmax(0,1fr) auto;align-items:center}
 .intro .btn{grid-area:1/2/4/3;margin:0;gap:6px;padding:10px 11px}
 .total{font-size:33px;margin:5px 0}
 .metrics > *{flex-direction:column;gap:3px;padding:2px}
 .metrics svg{display:none}
 .metrics{padding:12px 0}
 .insight .link {min-height:0}
 .insight > a {display:none}
 .more {gap:7px}
 .more .tile {display:none}
 .more a {padding:12px 4px;text-align:center;justify-content:center}
 .more h2 {font-size:16px}
 .more small,.metrics span {font-size:11px}
 .start {min-height:180px}
 .faded {font-size:12px}
}
</style>
