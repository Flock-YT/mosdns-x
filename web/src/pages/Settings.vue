<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { Check, CircleAlert, Database, ShieldCheck, Trash2, CalendarClock, HardDrive, LockKeyhole } from '@lucide/vue'
import { api, session, errorText, type Settings } from '../api'
import { settings, summary, notify, refresh, go } from '../state'
import { size, validPassword } from '../format'
import DialogBox from '../components/DialogBox.vue'

const storage = computed(()=>summary.value?.storage)
const draft = ref<Settings>({...settings.value!})
const clearLabels = {logs:'查询明细', stats:'汇总统计', all:'查询明细和汇总统计'}
const target = ref<keyof typeof clearLabels>('logs')
const confirmAction = ref<'save'|'clear'|'password'>()
const oldPassword = ref('')
const newPassword = ref('')
const repeated = ref('')
const error = ref('')
const busy = ref(false)
const changed = computed(()=>draft.value.logDays!==settings.value!.logDays || draft.value.statsDays!==settings.value!.statsDays || draft.value.logEnabled!==settings.value!.logEnabled)
const loss = computed(()=>{
  const parts = []
  if(draft.value.logDays<settings.value!.logDays)parts.push(draft.value.logDays+' 天前的明细')
  if(draft.value.statsDays<settings.value!.statsDays)parts.push(draft.value.statsDays+' 天前的汇总统计')
  return parts.join('、')
})
const pwdError = computed(()=>{
  if(newPassword.value&&!validPassword(newPassword.value))return '新密码应为 12 到 256 字节，不能全为空格。'
  if(repeated.value && newPassword.value !== repeated.value)return '两次输入的新密码不一致。'
  return ''
})
watch(settings,(s,prev)=>{
  if (s && (!prev || (draft.value.logDays === prev.logDays && draft.value.statsDays === prev.statsDays && draft.value.logEnabled === prev.logEnabled))) draft.value = {...s}
})
function ask(action:'save'|'clear'|'password'){
  error.value=''
  confirmAction.value=action
}
async function submit(){
  if(busy.value)return
  busy.value=true
  error.value=''
  try{
    if(confirmAction.value==='password'){
      await api('password','POST',{currentPassword:oldPassword.value,newPassword:newPassword.value})
      oldPassword.value='';newPassword.value='';repeated.value=''
      go('overview')
      session.value=null
      return
    }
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
          <div><b>记录查询明细</b><p class="small">客户端、域名、查询时间与结果</p></div>
          <button type="button" role="switch" aria-label="记录查询明细" :aria-checked="draft.logEnabled" @click="draft.logEnabled=!draft.logEnabled"><i/></button>
        </div>
        <div v-if="!draft.logEnabled" class="notice">停止记录新明细，已有明细到期清理。汇总统计与排行继续更新。</div>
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
        <div v-if="loss" class="notice warn"><CircleAlert/>将清理 {{ loss }}。保存前需再次确认。</div>
        <p v-else class="small">过期记录自动清理。延长期限无法恢复已删除的数据。</p>
        <div v-if="error&&!confirmAction" class="notice danger" role="alert">{{ error }}</div>
        <div class="actions">
          <button type="button" class="btn" v-if="changed" @click="draft={...settings!};error=''">取消</button>
          <button class="btn primary" :disabled="!changed||busy"><Check/>保存设置</button>
        </div>
      </form>
      <section class="panel stack">
        <div class="row"><span class="tile mint"><ShieldCheck/></span><h2>严格白名单</h2></div>
        <p>每个客户端必须使用自己的专属链接。下方仅显示基础地址，不能用于直接接入。</p>
        <code>{{ session?.publicURL }}</code>
        <a class="link" href="#clients">管理客户端</a>
      </section>
    </div>
    <div class="stack">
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
        <p class="small">清理仅影响控制台数据。插件与服务器运行日志按各自配置保留。</p>
      </section>
      <form class="panel stack" @submit.prevent="ask('password')">
        <div class="row"><span class="tile sand"><LockKeyhole/></span><h2>修改管理员密码</h2></div>
        <input type="hidden" autocomplete="username" value="admin" aria-label="账户" readonly />
        <div><label for="p0">当前密码</label><input id="p0" v-model="oldPassword" type="password" required autocomplete="current-password"/></div>
        <div><label for="p1">新密码</label><input id="p1" v-model="newPassword" type="password" required autocomplete="new-password" placeholder="12 至 256 字节"/></div>
        <div><label for="p2">重复新密码</label><input id="p2" v-model="repeated" type="password" required autocomplete="new-password"/></div>
        <small v-if="pwdError" class="red-text">{{ pwdError }}</small>
        <div class="actions"><button class="btn primary" :disabled="!!pwdError||busy">更新密码</button></div>
      </form>
    </div>
    <DialogBox v-if="confirmAction" :busy="busy" :title="confirmAction==='password'?'修改管理员密码':'确认清理数据'" @close="confirmAction=undefined;error=''">
      <div class="stack">
        <div class="notice warn"><Database/>
          <span v-if="confirmAction==='save'">新期限生效后将删除 {{ loss }}。清理后无法恢复。</span>
          <span v-else-if="confirmAction==='clear'">将清除所有客户端的{{ clearLabels[target] }}，包括今天的数据。此操作无法撤销。</span>
          <span v-else>修改密码后，所有管理会话将立即失效。请使用新密码重新登录。</span>
        </div>
        <div v-if="error" class="notice danger" role="alert">{{ error }}</div>
        <div class="actions">
          <button class="btn" :disabled="busy" @click="confirmAction=undefined;error=''">取消</button>
          <button class="btn" :class="confirmAction==='password'?'primary':'danger'" :disabled="busy" @click="submit">
            {{ confirmAction==='password'?'确认修改':confirmAction==='save'?'确认保存并清理':'确认清理' }}
          </button>
        </div>
      </div>
    </DialogBox>
  </div>
</template>
<style scoped>
.grid {align-items:start}
.usage {background:var(--bg);border-radius:12px;padding:15px}
.usage > div {flex:1}
[role=switch]{border-radius:20px;background:var(--muted);width:44px;display:flex;padding:3px}
[role=switch] i{width:19px;height:19px;background:white;border-radius:50%;box-shadow:var(--shadow);transition:transform .2s}
[role=switch][aria-checked=true]{background:var(--accent)}
[role=switch][aria-checked=true] i{transform:translateX(19px)}
</style>
