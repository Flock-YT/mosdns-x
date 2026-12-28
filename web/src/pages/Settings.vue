<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { Check, CircleAlert, Database, Link2, Trash2, CalendarClock, HardDrive, LockKeyhole } from '@lucide/vue'
import { api, session, errorText, type Settings } from '../api'
import { settings, summary, notify, refresh } from '../state'
import { size } from '../format'
import DialogBox from '../components/DialogBox.vue'

function listenerLabel(service: string, network: string) {
  if (service === 'panel') return 'Web 面板'
  return network === 'udp' || network === 'unixgram' ? 'DNS 查询（DoH3）' : 'DNS 查询（DoH2）'
}

const storage = computed(()=>summary.value?.storage)
const draft = ref<Settings>({...settings.value!})
const clearLabels = {logs:'查询明细', stats:'汇总统计', all:'查询明细和汇总统计'}
const target = ref<keyof typeof clearLabels>('logs')
const confirmAction = ref<'save'|'clear'>()
const error = ref('')
const busy = ref(false)
const changed = computed(()=>draft.value.logDays!==settings.value!.logDays || draft.value.statsDays!==settings.value!.statsDays || draft.value.logEnabled!==settings.value!.logEnabled)
const loss = computed(()=>{
  const parts = []
  if(draft.value.logDays<settings.value!.logDays)parts.push(draft.value.logDays+' 天前的明细')
  if(draft.value.statsDays<settings.value!.statsDays)parts.push(draft.value.statsDays+' 天前的汇总统计')
  return parts.join('、')
})
watch(settings,(s,prev)=>{
  if (s && (!prev || (draft.value.logDays === prev.logDays && draft.value.statsDays === prev.statsDays && draft.value.logEnabled === prev.logEnabled))) draft.value = {...s}
})
function ask(action:'save'|'clear'){
  error.value=''
  confirmAction.value=action
}
async function submit(){
  if(busy.value)return
  busy.value=true
  error.value=''
  try{
    if(confirmAction.value==='clear'){
      await api('clear','POST',{target:target.value,confirm:true})
      notify('已清理'+clearLabels[target.value]+'。')
      refresh()
    }else{
      const data=await api<Settings>('settings','PUT',{...draft.value,confirm:confirmAction.value==='save'})
      settings.value=data
      draft.value={...data}
      notify('数据保留设置已保存。')
    }
    confirmAction.value=undefined
  }catch(e){error.value=errorText(e)}
  finally{busy.value=false}
}
</script>
<template>
  <div class="grid two">
    <div class="stack">
      <form class="panel stack" @submit.prevent="loss ? ask('save') : submit()">
        <div class="row"><span class="tile"><CalendarClock/></span><h2>数据保留</h2></div>
        <div class="split">
          <b>记录查询明细</b>
          <button type="button" role="switch" aria-label="记录查询明细" :aria-checked="draft.logEnabled" @click="draft.logEnabled=!draft.logEnabled"><i/></button>
        </div>
        <small v-if="draft.logEnabled">明细包含请求 IP、传入和上游 ECS、应答记录及缓存命中状态。</small>
        <div v-else class="notice">已有明细保留至到期，汇总统计继续更新。</div>
        <div>
          <label for="detail-days">查询明细保留天数</label>
          <input id="detail-days" v-model.number="draft.logDays" type="number" min="1" max="365" required/>
          <small>1 到 365 天</small>
        </div>
        <div>
          <label for="stats-days">汇总统计保留天数</label>
          <input id="stats-days" v-model.number="draft.statsDays" type="number" min="1" max="3650" required/>
          <small>1 到 3650 天</small>
        </div>
        <div v-if="loss" class="notice warn"><CircleAlert/>将清理 {{ loss }}。</div>
        <div v-if="error&&!confirmAction" class="notice danger" role="alert">{{ error }}</div>
        <div class="actions">
          <button type="button" class="btn" v-if="changed" @click="draft={...settings!};error=''">取消</button>
          <button class="btn primary" :disabled="!changed||busy"><Check/>保存设置</button>
        </div>
      </form>
      <section class="panel stack">
        <div class="row"><span class="tile sand"><LockKeyhole/></span><h2>管理员账号</h2></div>
        <p>如需更改账号或密码，请修改主配置文件中的 <code>console</code> 设置并重启服务。重启后需重新登录。</p>
      </section>
    </div>
    <div class="stack">
      <section class="panel stack">
        <div class="split">
          <div class="row"><span class="tile mint"><Link2/></span><h2>服务端口</h2></div>
          <a class="link" href="#users">管理用户</a>
        </div>
        <div class="listeners">
          <div class="split" v-for="(listener,i) in session?.listeners" :key="i">
            <span>{{ listenerLabel(listener.service, listener.network) }} · {{ listener.network.toUpperCase() }}</span>
            <code>{{ listener.addr }}</code>
          </div>
          <div class="split">
            <span>DoH 对外地址</span>
            <code>{{ session?.publicURL }}</code>
          </div>
        </div>
        <small>面板和 DNS 查询使用独立端口。修改配置文件后重启服务生效。</small>
      </section>
      <section class="panel stack">
        <div class="row"><span class="tile violet"><HardDrive/></span><h2>本地存储</h2></div>
        <div v-if="storage" class="row usage">
          <div><small>统计占用</small><h2>{{ size(storage.bytes) }}</h2></div>
          <div><small>磁盘可用</small><h2>{{ size(storage.freeBytes) }}</h2></div>
        </div>
        <p v-else>统计存储暂不可用。</p>
        <div class="cluster">
          <select v-model="target" aria-label="清理范围" class="grow">
            <option v-for="(label,value) in clearLabels" :key="value" :value="value">{{ label }}</option>
          </select>
          <button class="btn" :disabled="busy" @click="ask('clear')"><Trash2/>清理数据</button>
        </div>
      </section>
    </div>
    <DialogBox v-if="confirmAction" :busy="busy" title="确认清理数据" @close="confirmAction=undefined;error=''">
      <div class="stack">
        <div class="notice warn"><Database/>
          <span v-if="confirmAction==='save'">新期限生效后将删除 {{ loss }}。清理后无法恢复。</span>
          <span v-else>将清除所有用户的{{ clearLabels[target] }}，包括今天的数据。此操作无法撤销。</span>
        </div>
        <div v-if="error" class="notice danger" role="alert">{{ error }}</div>
        <div class="actions">
          <button class="btn" :disabled="busy" @click="confirmAction=undefined;error=''">取消</button>
          <button class="btn danger" :disabled="busy" @click="submit">
            {{ confirmAction==='save'?'确认保存并清理':'确认清理' }}
          </button>
        </div>
      </div>
    </DialogBox>
  </div>
</template>
<style scoped>
.grid {align-items:start}
.listeners > div {padding:10px 0}
.listeners > div + div {border-top:1px solid var(--line)}
.listeners > div:first-child {padding-top:0}
.listeners > div:last-child {padding-bottom:0}
.listeners span {color:var(--dim);font-size:13px}
.usage {background:var(--bg);border-radius:12px;padding:15px}
.usage > div {flex:1}
[role=switch]{border-radius:20px;background:var(--muted);width:44px;display:flex;padding:3px}
[role=switch] i{width:19px;height:19px;background:white;border-radius:50%;box-shadow:var(--shadow);transition:transform .2s}
[role=switch][aria-checked=true]{background:var(--accent)}
[role=switch][aria-checked=true] i{transform:translateX(19px)}
</style>
