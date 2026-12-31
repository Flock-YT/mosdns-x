<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount } from 'vue'
import { ChevronLeft, ChevronRight, CircleAlert, Search, FilterX, LoaderCircle, Trash2 } from '@lucide/vue'
import { api, errorText, type LogPage } from '../api'
import { users, servers, serverName, selectedServer, scopeHasDoH, selectedUser, selectedDomain, clearFilters, userMap, userName, loadLogUsers, inspectLog, notify, queryString, refreshVersion, interval, failureLogs, page } from '../state'
import { ms, stamp } from '../format'
import { useLocations } from '../locations'
import LocationSource from '../components/LocationSource.vue'
import LogDomain from '../components/LogDomain.vue'
import Empty from '../components/Empty.vue'
import StorageNotice from '../components/StorageNotice.vue'
import ClearDataDialog from '../components/ClearDataDialog.vue'

const domain = ref('')
const type = ref('')
const code = ref(failureLogs.value ? 'SERVFAIL' : '')
const result = ref<LogPage>()
const details = computed(() => result.value?.items || [])
const cursor = ref('')
const pages = ref([''])
const error = ref('')
const loading = ref(false)
const locations = useLocations(() => loading.value ? undefined : result.value?.locationIPs)
const confirmClear = ref(false)
const filterKey = computed(()=>[interval.value.from, interval.value.to, selectedServer.value, selectedUser.value,selectedDomain.value,refreshVersion.value])
let pending:AbortController | undefined
let filters={domain:'',type:'',rcode:code.value}
async function load(page=1){
  pending?.abort()
  const controller = new AbortController()
  pending=controller
  loading.value=true
  error.value=''
  const params=queryString()
  if(!selectedDomain.value)params.set('domain',filters.domain)
  params.set('type',filters.type)
  params.set('rcode',filters.rcode)
  const next=page>pages.value.length ? cursor.value : pages.value[page-1]
  params.set('cursor',next)
  try{
    const data=await api<LogPage>('logs?'+params,'GET',undefined,controller.signal)
    if(controller.signal.aborted)return
    result.value=data
    pages.value=page===1?['']:[...pages.value.slice(0,page-1),next]
    cursor.value=data.nextCursor
    void loadLogUsers(details.value, controller.signal).catch(()=>{
      if(!controller.signal.aborted)notify('无法读取历史用户名，暂时显示用户 ID 前缀。')
    })
  }catch(e){
    if(controller.signal.aborted)return
    error.value=errorText(e)
    result.value=undefined
    cursor.value=''
    pages.value=['']
  }finally{if(!controller.signal.aborted)loading.value=false}
}
function search(){
  filters={domain:domain.value.trim(),type:type.value.trim().toUpperCase(),rcode:code.value.trim().toUpperCase()}
  load()
}
function reset(){domain.value='';type.value='';code.value='';clearFilters();search()}
watch(failureLogs, failed => {
  if (page.value !== 'logs') return
  code.value = failed ? 'SERVFAIL' : ''
  search()
})
watch(filterKey,()=>load(),{immediate:true})
onBeforeUnmount(()=>pending?.abort())
</script>
<template>
  <StorageNotice :storage="result?.storage" />
  <section class="panel">
    <form class="cluster panel-title" @submit.prevent="search">
      <select v-if="scopeHasDoH" v-model="selectedUser" aria-label="用户">
        <option value="">全部用户</option>
        <option v-if="selectedUser&&!userMap.has(selectedUser)" :value="selectedUser">{{ userName(selectedUser) }}</option>
        <option v-for="c of users" :key="c.id" :value="c.id">{{ c.name }}</option>
      </select>
      <input v-if="!selectedDomain" v-model="domain" aria-label="域名" type="search" placeholder="域名关键词或 =完整域名" title="以 = 开头可精确匹配，例如 =example.org" class="domain" maxlength="256"/>
      <input v-model="type" type="search" aria-label="查询类型" placeholder="类型，如 A" list="qtypes" maxlength="16" />
      <datalist id="qtypes"><option v-for="t in ['A','AAAA','HTTPS','PTR','TXT','NS','MX','CNAME','SRV']" :key="t">{{ t }}</option></datalist>
      <input v-model="code" type="search" aria-label="响应码" placeholder="响应码" list="rcodes" maxlength="24" />
      <datalist id="rcodes"><option v-for="t in ['NOERROR','NXDOMAIN','SERVFAIL','REFUSED','FORMERR']" :key="t">{{ t }}</option></datalist>
      <button class="btn primary"><Search/>查询</button><button class="icon-btn" type="button" aria-label="重置条件" title="重置条件" @click="reset"><FilterX/></button>
      <button type="button" class="btn red-text push" @click="confirmClear=true"><Trash2/>清除全部查询日志</button>
    </form>
    <div v-if="error" class="notice danger" role="alert"><CircleAlert/>{{ error }}</div>
    <div v-else-if="loading" class="notice" role="status"><LoaderCircle class="spin"/>正在读取明细…</div>
    <Empty v-else-if="!details.length" title="没有匹配的查询明细" />
    <template v-else>
      <LocationSource v-if="Object.keys(locations).length" />
      <div class="log headings"><span>时间 ↓</span><span>用户</span><span>域名</span><span>请求IP</span><span>类型</span><span>协议</span><span>响应码</span><span>耗时</span></div>
      <div class="log" v-for="(row,i) in details" :key="i">
        <small>{{ stamp(row.time) }}<span class="source" v-if="servers.length > 1 && !selectedServer">{{ serverName(row.serverId) }}</span></small><b class="wrap">{{ userName(row.userId) }}</b>
        <LogDomain class="log-domain" :row="row" @inspect="inspectLog(row)" />
        <span class="client"><span>请求IP </span>{{ row.details?.clientIp || '—' }}
          <small v-if="row.details?.clientIp && locations[row.details.clientIp]">{{ locations[row.details.clientIp] }}</small>
        </span>
        <span>{{ row.type }}</span><span>{{ row.protocol }}</span>
        <span class="badge" :class="{warn:row.rcode!=='NOERROR'}">{{ row.rcode }}</span>
        <span>{{ ms(row.latencyMs) }} ms</span>
      </div>
      <div class="split footer">
        <small>第 {{ pages.length }} 页 · 本页 {{ details.length }} 条</small>
        <div class="cluster">
          <button class="btn" :disabled="pages.length===1" @click="load(pages.length-1)"><ChevronLeft/>上一页</button>
          <button class="btn" :disabled="!cursor" @click="load(pages.length+1)">下一页<ChevronRight/></button>
        </div>
      </div>
    </template>
  </section>
  <ClearDataDialog v-if="confirmClear" target="logs" @close="confirmClear=false" />
</template>
<style scoped>
.source{display:block;color:var(--blue);font-size:12px;margin-top:3px;overflow-wrap:anywhere}
form input {width:125px;flex:1 1 105px}
form .domain {flex:2 1 160px}
select {max-width:200px}
.log {display:grid;grid-template-columns:94px minmax(68px,.8fr) minmax(145px,2.1fr) minmax(114px,1.15fr) 55px 48px 108px 80px;gap:10px;align-items:center;padding:13px 6px;font-size:13px;border-top:1px solid var(--line);overflow-wrap:anywhere}
.client > span{display:none}
.client > small{display:block;margin-top:3px;line-height:1.4}
.badge {justify-self:start}
.log > :last-child{text-align:right}
.headings {color:var(--dim);background:var(--bg);font-weight:550;border-radius:8px;border-top:0}
.footer{margin-top:18px}
@media(max-width:1100px){
 .log {display:flex;flex-wrap:wrap;gap:8px 14px}
 .log-domain{order:-1;flex-basis:100%}
 .client{order:-1;flex-basis:100%}
 .client > span{display:inline;color:var(--dim)}
 .headings{display:none}
 .log small{margin-right:auto}
}
@media(max-width:620px){form .domain,select{width:100%;max-width:none;flex-basis:100%}}
</style>
