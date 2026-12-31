<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { Check, CircleAlert, Database, Link2, Trash2, CalendarClock, HardDrive, LockKeyhole, PanelsTopLeft } from '@lucide/vue'
import { api, session, errorText, type LoginSettings, type Settings } from '../api'
import { settings, loginSettings, summary, notify, hasDoH, serverName } from '../state'
import { listenerLabel, size } from '../format'
import LocationSettings from '../components/LocationSettings.vue'
import DialogBox from '../components/DialogBox.vue'
import RuntimeSettings from '../components/RuntimeSettings.vue'
import ClearDataDialog, { clearLabels, type ClearTarget } from '../components/ClearDataDialog.vue'

const lanHTTP = computed(() => session.value?.listeners.some(l => l.service === 'panel' && l.panelMode === 'lan'))
const storage = computed(()=>summary.value?.storage)
const draft = ref<Settings>({...settings.value!})
const target = ref<ClearTarget>('logs')
const clearTarget = ref<ClearTarget>()
const confirmSave = ref(false)
const error = ref('')
const busy = ref(false)
const savingLogin = ref(false)
const loginError = ref('')
async function toggleLogin() {
  if (!loginSettings.value || savingLogin.value) return
  const before = session.value
  savingLogin.value = true
  loginError.value = ''
  try {
    const saved = await api<LoginSettings>('settings/login', 'PUT', { generic: !loginSettings.value.generic })
    if (session.value !== before) return
    loginSettings.value = saved
    notify(saved.generic ? '已开启登录页伪装。' : '已恢复原登录页。')
  } catch (e) { loginError.value = errorText(e) }
  finally { savingLogin.value = false }
}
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
function askSave(){
  error.value=''
  confirmSave.value=true
}
async function submit(){
  if(busy.value)return
  busy.value=true
  error.value=''
  try{
    const data=await api<Settings>('settings','PUT',{...draft.value,confirm:confirmSave.value})
    settings.value=data
    draft.value={...data}
    notify('数据保留设置已保存。')
    confirmSave.value=false
  }catch(e){error.value=errorText(e)}
  finally{busy.value=false}
}
</script>
<template>
  <div class="grid two">
    <div class="stack">
      <form class="panel stack" @submit.prevent="loss ? askSave() : submit()">
        <div class="row"><span class="tile"><CalendarClock/></span><h2>数据保留</h2></div>
        <div class="split">
          <b>记录查询明细</b>
          <button type="button" role="switch" aria-label="记录查询明细" :aria-checked="draft.logEnabled" @click="draft.logEnabled=!draft.logEnabled"><i/></button>
        </div>
        <small>明细包含请求 IP、传入和转发的 ECS、上游地址、应答记录及缓存命中状态。来源 IP 统计和上游排行随明细一起记录、保留和清除。</small>
        <div v-if="!draft.logEnabled" class="notice">已有明细保留至到期，汇总统计继续更新。</div>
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
        <div v-if="error&&!confirmSave" class="notice danger" role="alert">{{ error }}</div>
        <div class="split">
          <div class="cluster clear-actions">
            <button type="button" class="btn red-text" :disabled="busy" @click="clearTarget='logs'"><Trash2/>清除查询明细</button>
            <button type="button" class="btn red-text" :disabled="busy" @click="clearTarget='stats'"><Trash2/>清除汇总统计</button>
          </div>
          <div class="actions push">
            <button type="button" class="btn" v-if="changed" @click="draft={...settings!};error=''">取消</button>
            <button class="btn primary" :disabled="!changed||busy"><Check/>保存设置</button>
          </div>
        </div>
      </form>
      <RuntimeSettings />
      <section class="panel stack">
        <div class="split">
          <div class="row"><span class="tile"><PanelsTopLeft/></span><h2 id="login-style">登录页伪装</h2></div>
          <button v-if="loginSettings" type="button" role="switch" aria-labelledby="login-style"
            aria-describedby="login-style-help" :aria-checked="loginSettings.generic" :disabled="savingLogin"
            @click="toggleLogin"><i/></button>
        </div>
        <p id="login-style-help">开启后，所有访客看到通用的「管理后台」登录页。切换后自动保存，已打开的登录页刷新后生效。</p>
        <div v-if="loginError" class="notice danger" role="alert"><CircleAlert/>{{ loginError }}</div>
      </section>
      <section class="panel stack">
        <div class="row"><span class="tile sand"><LockKeyhole/></span><h2>管理员账号</h2></div>
        <p>如需更改账号或密码，请修改主配置文件中的 <code>console</code> 设置并重启服务。重启后需重新登录。</p>
      </section>
    </div>
    <div class="stack">
      <LocationSettings />
      <section class="panel stack">
        <div class="split">
          <div class="row"><span class="tile mint"><Link2/></span><h2>服务监听</h2></div>
          <a v-if="hasDoH" class="link" href="#users">管理用户</a>
        </div>
        <div class="listeners">
          <div class="split" v-for="(listener,i) in session?.listeners" :key="i">
            <span>{{ listener.serverId ? serverName(listener.serverId) + " · " : "" }}{{ listenerLabel(listener) }} · {{ listener.network.toUpperCase() }}</span>
            <code>{{ listener.addr }}</code>
          </div>
          <div v-if="hasDoH" class="split">
            <span>DoH 对外地址</span>
            <code>{{ session?.publicURL }}</code>
          </div>
        </div>
        <div v-if="lanHTTP" class="notice warn"><CircleAlert/>局域网 HTTP 会明文传输密码和会话信息。请仅在可信网络中使用。</div>
        <small>面板和 DNS 查询分别监听。修改配置文件后重启服务生效。</small>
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
          <button class="btn" :disabled="busy" @click="clearTarget=target"><Trash2/>清理数据</button>
        </div>
      </section>
    </div>
    <ClearDataDialog v-if="clearTarget" :target="clearTarget" @close="clearTarget=undefined" />
    <DialogBox v-if="confirmSave" :busy="busy" title="确认保存并清理" @close="confirmSave=false;error=''">
      <div class="stack">
        <div class="notice warn"><Database/>
          <span>新期限生效后将删除 {{ loss }}。清理后无法恢复。</span>
        </div>
        <div v-if="error" class="notice danger" role="alert">{{ error }}</div>
        <div class="actions">
          <button class="btn" :disabled="busy" @click="confirmSave=false;error=''">取消</button>
          <button class="btn danger" :disabled="busy" @click="submit">确认保存并清理</button>
        </div>
      </div>
    </DialogBox>
  </div>
</template>
<style scoped>
.grid {align-items:start}
.clear-actions .btn {padding-inline:10px;gap:5px}
.listeners > div {padding:10px 0}
.listeners > div + div {border-top:1px solid var(--line)}
.listeners > div:first-child {padding-top:0}
.listeners > div:last-child {padding-bottom:0}
.listeners span {overflow-wrap:anywhere;color:var(--dim);font-size:13px}
.usage {background:var(--bg);border-radius:12px;padding:15px}
.usage > div {flex:1}
[role=switch]{border-radius:20px;background:var(--muted);width:44px;display:flex;padding:3px}
[role=switch] i{width:19px;height:19px;background:white;border-radius:50%;box-shadow:var(--shadow);transition:transform .2s}
[role=switch][aria-checked=true]{background:var(--accent)}
[role=switch][aria-checked=true] i{transform:translateX(19px)}
</style>
