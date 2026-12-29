<script setup lang="ts">
import { defineAsyncComponent, computed, ref, watch, onBeforeUnmount } from 'vue'
import { ShieldCheck, ShieldX, TriangleAlert, ClipboardList, Activity, Globe2, Network } from '@lucide/vue'
import { api, session, errorText, type Audit } from '../api'
import { interval, summary, refreshVersion, hasDoH, servers } from '../state'
import { bucketBounds, num, stamp, span } from '../format'
import Empty from '../components/Empty.vue'
import ServerSelect from '../components/ServerSelect.vue'
import ClientIPs from '../components/ClientIPs.vue'

const Trend = defineAsyncComponent(() => import('../components/Trend.vue'))
const data = computed(()=>summary.value!)
const ipServer = ref(servers.value.length === 1 ? servers.value[0].serverId : '')
const hasPlainDNS = computed(() => session.value?.listeners.some(l =>
  l.service === 'dns' && ['UDP','TCP','DoT','DoQ'].includes(l.protocol || '')))
const audit = ref<Audit[]>([])
const error = ref('')
const loading = ref(true)
const visible = ref(10)
const outliers = computed(() => {
  const trend = data.value.trend
  const avg = data.value.total/trend.length
  return trend.map((p,i)=>({ ...p, bounds: bucketBounds(trend,i,interval.value) }))
    .filter(p=>p.total>=10 && p.total>=avg*3).sort((a,b)=>b.total-a.total).slice(0,5)
})
const abort = new AbortController()
let seq=0
watch(refreshVersion,async()=>{
  const id=++seq
  loading.value=true
  error.value=''
  try{
    const data=await api<{entries:Audit[]}>('audit','GET',undefined,abort.signal)
    if(id===seq) audit.value=data.entries||[]
  }catch(e){if(id===seq)error.value=errorText(e)}
  finally{if(id===seq)loading.value=false}
},{immediate:true})
onBeforeUnmount(()=>abort.abort())
</script>
<template>
  <div class="stack">
    <div v-if="hasDoH" class="grid two">
      <section class="panel row"><span class="tile sand"><ShieldX /></span><div><small>授权拒绝 · 全局</small><h2>{{ num(data.rejected) }} 次</h2></div></section>
      <section class="panel row"><span class="tile red"><TriangleAlert /></span><div><small>请求格式错误 · 全局</small><h2>{{ num(data.malformed) }} 次</h2></div></section>
    </div>
    <section v-if="hasDoH" class="panel">
      <h2 class="panel-title">授权拒绝趋势</h2>
      <Trend v-if="data.rejected" :data="data.trend" kind="rejected"/>
      <Empty v-else title="此时段没有授权拒绝" :icon="ShieldCheck"/>
    </section>
    <section v-if="hasDoH" class="panel">
      <div class="split panel-title">
        <div class="row"><Globe2/><h2>用户公网 IP</h2></div>
        <small>已授权的 DoH 请求 · 不含内网地址</small>
      </div>
      <ClientIPs/>
    </section>
    <section v-if="hasPlainDNS" class="panel">
      <div class="split panel-title">
        <div class="row"><Network/><h2>非 DoH 来源 IP</h2></div>
        <ServerSelect v-model="ipServer" label="非 DoH 服务筛选" />
      </div>
      <ClientIPs :server-id="ipServer"/>
    </section>
    <section class="panel">
      <div class="split panel-title">
        <div class="row"><Activity/><h2>高频查询时段</h2></div>
        <small>≥ 3 倍均值 · ≥ 10 次 · 前 5 名</small>
      </div>
      <div class="split item" v-for="p in outliers" :key="p.time">
        <span>{{ span(...p.bounds) }}</span>
        <b>{{ num(p.total) }} 次</b>
      </div>
      <div class="item" v-if="!outliers.length">未发现显著的查询高峰</div>
    </section>
    <section class="panel">
      <div class="split panel-title"><div class="row"><ClipboardList/><h2>管理操作记录</h2></div><small>全部时段</small></div>
      <p v-if="error" role="alert" class="red-text">{{ error }}</p>
      <p v-else-if="loading" role="status">正在读取操作记录…</p>
      <p v-else-if="!audit.length">暂无操作记录</p>
      <template v-else>
        <div class="item split" v-for="(a,i) in audit.slice(0,visible)" :key="i">
          <b>{{ a.action }}</b><span class="wrap">{{ a.detail }}</span><small class="push">{{ stamp(a.time) }}</small>
        </div>
        <button v-if="visible<audit.length" class="link" @click="visible+=20">显示更多</button>
      </template>
    </section>
  </div>
</template>
<style scoped>
.item {font-size:13px;padding:14px 0;justify-content:flex-start}
.item+.item {border-top:1px solid var(--line)}
.item span {color:var(--dim)}
</style>
