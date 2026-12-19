<script setup lang="ts">
import { ref, computed } from 'vue'
import { CircleAlert, History, MonitorSmartphone, Search, Plus, Pencil, RotateCcw, Trash2, Play, Pause, ChevronRight } from '@lucide/vue'
import { api, errorText, type Client, type Credential } from '../api'
import {
  clients, summary, refresh, showWizard, updateClient, go, selectedClient, selectedDomain, notify,
} from '../state'
import { num, stamp } from '../format'
import DeviceIcon from '../components/DeviceIcon.vue'
import Empty from '../components/Empty.vue'
import DialogBox from '../components/DialogBox.vue'
import Wizard from '../components/Wizard.vue'

const query = ref('')
const filter = ref('all')
const counts = computed(()=>new Map(summary.value?.clients.map(c=>[c.name,c.count])))
const visible = computed(()=>clients.value.filter(c=>
  c.name.toLowerCase().includes(query.value.trim().toLowerCase())
  && (filter.value==='all' || c.enabled===(filter.value==='enabled'))))
const labels = {rename:'重命名',reset:'重置凭证',remove:'删除客户端',toggle:'更改状态'}
type Action = keyof typeof labels
const dialog = ref<{key:Action; client:Client}>()
const name = ref('')
const issued = ref<Credential>()
const busy = ref(false)
const error = ref('')
function open(key:Action,client:Client){
  name.value=client.name
  error.value=''
  dialog.value={key,client}
}
function inspect(id:string,where:'logs'|'overview'){
  selectedClient.value=id
  selectedDomain.value=''
  go(where)
}
async function save() {
  if(!dialog.value||busy.value)return
  const {key,client}=dialog.value
  busy.value=true
  const path='clients/'+encodeURIComponent(client.id)
  error.value=''
  try{
    if(key==='remove'){
      await api(path,'DELETE')
      updateClient(client,true)
      if(selectedClient.value===client.id) selectedClient.value=''
      notify('客户端已删除，链接已失效。')
    } else if(key==='reset'){
      issued.value=await api<Credential>(path+'/reset','POST',{})
      updateClient(issued.value.client)
    } else {
      const body=key==='rename'?{name:name.value.trim()}:{enabled:!client.enabled}
      const result=await api<{client:Client}>(path,'PATCH',body)
      updateClient(result.client)
      notify(key==='rename'?'名称已更新。':result.client.enabled?'已恢复访问。':'已停用该客户端。')
    }
    dialog.value=undefined
    refresh()
  } catch(e){error.value=errorText(e)}
  finally{busy.value=false}
}
</script>
<template>
  <div class="stack">
    <section class="panel">
      <div class="split panel-title">
        <h2>访问白名单 <span class="tag">{{ clients.length }}</span></h2>
        <div class="cluster">
          <label class="search"><Search/><input v-model="query" type="search" aria-label="查找客户端" placeholder="查找客户端" /></label>
          <select v-model="filter" aria-label="客户端状态">
            <option value="all">全部状态</option><option value="enabled">已启用</option><option value="disabled">已停用</option>
          </select>
        </div>
      </div>
      <Empty v-if="!clients.length" :icon="MonitorSmartphone" title="尚未授权任何客户端" hint="添加客户端，复制专属链接，配置设备后验证首次查询。">
        <button class="btn primary" @click="showWizard=true"><Plus/>添加第一台设备</button>
      </Empty>
      <Empty v-else-if="!visible.length" title="没有匹配的客户端"><button class="link" @click="query='';filter='all'">清除搜索条件</button></Empty>
      <template v-else>
        <p class="small">点选名称查看所选时段的用量与域名排行。完整链接仅在创建或重置时显示。</p>
        <div v-for="c of visible" :key="c.id" class="client">
          <div class="row">
            <DeviceIcon :name="c.name"/>
            <div class="grow">
              <button class="link wrap" @click="inspect(c.id,'overview')">{{ c.name }}<ChevronRight :size="15" /></button>
              <div><small>{{ summary ? num(counts.get(c.id)||0)+' 次查询' : '统计暂不可用' }}</small></div>
            </div>
          </div>
          <div>
            <span class="badge" :class="{muted:!c.enabled,warn:c.enabled && !c.lastSeen}">{{ !c.enabled?'已停用':c.lastSeen?'已接入':'等待首次查询' }}</span>
            <div><small>{{ c.lastSeen?'最近查询 '+stamp(c.lastSeen):'创建于 '+stamp(c.createdAt) }}</small></div>
          </div>
          <div class="cluster buttons">
            <button class="icon-btn" :aria-label="c.name+' 查询日志'" title="查询日志" @click="inspect(c.id,'logs')"><History/></button>
            <button class="icon-btn" :aria-label="c.name+' 重命名'" title="重命名" @click="open('rename',c)"><Pencil/></button>
            <button class="icon-btn" :aria-label="c.name+' 重置凭证'" title="重置凭证" @click="open('reset',c)"><RotateCcw/></button>
            <button class="icon-btn red-text" :aria-label="c.name+' 删除'" title="删除" @click="open('remove',c)"><Trash2/></button>
            <button class="btn" @click="open('toggle',c)">
              <Pause v-if="c.enabled" :size="15"/><Play v-else :size="15"/>{{ c.enabled?'停用':'启用' }}
            </button>
          </div>
        </div>
      </template>
    </section>
    <Wizard v-if="issued" :issued="issued" @close="issued=undefined"/>
    <DialogBox v-if="dialog" :title="dialog.key==='toggle'?(dialog.client.enabled?'停用客户端':'启用客户端'):labels[dialog.key]" :busy="busy" @close="dialog=undefined">
      <form class="stack" @submit.prevent="save">
        <div class="row"><DeviceIcon :name="dialog.client.name"/><b class="wrap">{{ dialog.client.name }}</b></div>
        <div v-if="dialog.key==='rename'"><label for="rename">新名称</label><input id="rename" v-model="name" maxlength="64" required autofocus /></div>
        <p v-else-if="dialog.key==='toggle'">{{ dialog.client.enabled?'所有使用此链接的设备都将失去访问权限，历史统计保留。':'所有持有当前链接的设备都将恢复访问。' }}</p>
        <p v-else-if="dialog.key==='reset'">旧链接将立即失效。请将新链接重新配置到受影响的设备，历史统计保持不变。{{ dialog.client.enabled?'':'此客户端已停用，启用后才能接收查询。' }}</p>
        <p v-else>删除后所有使用该链接的设备都将失去访问权限，历史统计按原期限保留。此操作无法撤销。</p>
        <div v-if="error" class="notice danger" role="alert"><CircleAlert/>{{ error }}</div>
        <div class="actions">
          <button type="button" class="btn" :disabled="busy" @click="dialog=undefined">取消</button>
          <button class="btn" :class="dialog.key==='remove'||dialog.key==='reset'||(dialog.key==='toggle'&&dialog.client.enabled)?'danger':'primary'"
            :disabled="busy||(dialog.key==='rename'&&(!name.trim()||name.trim()===dialog.client.name))">确认{{ dialog.key==='toggle'?(dialog.client.enabled?'停用':'启用'):labels[dialog.key] }}</button>
        </div>
      </form>
    </DialogBox>
  </div>
</template>
<style scoped>
.search{position:relative;margin:0;min-width:0;flex:1}
.search svg{position:absolute;left:11px;top:12px;color:var(--dim)}
.search input {padding-left:36px}
.client {display:grid;grid-template-columns:minmax(0,1fr) minmax(175px,.8fr) auto;align-items:center;gap:15px;padding:18px 0}
.client+.client{border-top:1px solid var(--line)}
.client:last-child{padding-bottom:0}
.client .link{color:var(--ink);font-size:15px;max-width:100%}
.client small{display:block;margin-top:4px}
.buttons{gap:2px;justify-content:flex-end}
.buttons .btn{margin-left:5px}
@media(max-width:1070px){
 .client {grid-template-columns:1fr 1fr}
 .buttons {grid-column:1/-1;justify-content:flex-start}
 .buttons .btn{margin-left:auto}
}
@media(max-width:500px){
 .client {grid-template-columns:minmax(0,1fr);gap:9px}
 .client > div:nth-child(2){display:flex;gap:6px;align-items:center;flex-wrap:wrap}
}
</style>
