<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'
import { Check, Globe2, LoaderCircle, Play, Trash2 } from '@lucide/vue'
import { api, errorText, session } from '../api'
import { locationRevision, sourceChanged } from '../locations'
import { notify } from '../state'
import DialogBox from './DialogBox.vue'

const route = 'settings/locations'
const mappings = [
  ['country', '两位国家码', 'data.country_code'],
  ['region', '地区', 'data.region'],
  ['city', '城市', 'data.city'],
  ['as', '网络或运营商', 'data.isp'],
  ['label', '完整文本（优先）', 'data.location'],
] as const
type Field = typeof mappings[number][0]
type Saved = {
  custom: boolean; url: string; method: string; headers: Record<string,string> | null; body: string
  cacheDays: number; fields: Record<Field,string>; prepare: string; parse: string
  hasSecret: boolean; unavailable: boolean
}
const blank = (): Saved => ({
  custom: false, url: '', method: 'GET', headers: null, body: '', cacheDays: 0,
  fields: {country:'',region:'',city:'',as:'',label:''}, prepare: '', parse: '',
  hasSecret: false, unavailable: false,
})
const saved = ref<Saved>()
const draft = ref(blank())
const headerText = ref('')
const secret = ref('')
const removeKey = ref(false)
const testIP = ref('')
const result = ref('')
const error = ref('')
const busy = ref('')
const confirmClear = ref(false)
const ctrl = new AbortController()
onScopeDispose(() => ctrl.abort())
const sameTarget = computed(() => saved.value?.hasSecret && draft.value.url.trim() === saved.value.url)
const snapshot = computed(() => JSON.stringify([draft.value, headerText.value,secret.value,removeKey.value]))
const initial = ref('')
const changed = computed(() => snapshot.value !== initial.value)
watch([snapshot,testIP,locationRevision], () => { result.value = ''; error.value = '' }, {flush:'sync'})

function reset(value: Saved) {
  saved.value = value
  draft.value = {...blank(), ...value, method:value.method || 'GET', fields:{...blank().fields,...value.fields}}
  headerText.value = Object.entries(value.headers || {}).map(([k,v]) => k + ': ' + v).join('\n')
  secret.value = ''
  removeKey.value = false
  initial.value = snapshot.value
  result.value = error.value = ''
}
function payload() {
  const d = draft.value
  if (!d.custom) return {custom:false}
  const headers: Record<string,string> = Object.create(null)
  for (const line of headerText.value.split('\n')) {
    if (!line.trim()) continue
    const split = line.indexOf(':')
    if (split < 1) throw new Error('请求头每行填写一项，例如 Authorization: Bearer {key}')
    headers[line.slice(0,split).trim()] = line.slice(split+1).trim()
  }
  return {
    custom:true,method:d.method,url:d.url.trim(),headers,body:d.method==='POST'?d.body:'',
    fields:d.fields,prepare:d.prepare,parse:d.parse,cacheDays:d.cacheDays,
    secret:removeKey.value?'':secret.value,keepSecret:!!sameTarget.value && !secret.value && !removeKey.value,
  }
}
async function run(action:'load'|'save'|'test'|'clear') {
  if (busy.value) return
  busy.value = action
  result.value = error.value = ''
  const revision = locationRevision.value
  const before = session.value
  try {
    if (action==='clear') {
      await api(route+'/clear','POST',{confirm:true},ctrl.signal)
      sourceChanged(!!saved.value?.custom)
      notify('归属地缓存已清空。')
    } else if (action==='test') {
      const data = await api<{label:string}>(route+'/test','POST',{ip:testIP.value.trim(),draft:payload()},ctrl.signal)
      if (revision===locationRevision.value) result.value = data.label
    } else {
      const saving = action==='save'
      const data = await api<Saved>(route,saving?'PUT':'GET',saving?payload():undefined,ctrl.signal)
      if (before!==session.value) return
      reset(data)
      if (saving) {
        sourceChanged(data.custom)
        notify('归属地设置已保存。')
      }
    }
  } catch (e) { if (revision===locationRevision.value) error.value = errorText(e) }
  finally { busy.value = ''; confirmClear.value = false }
}
onMounted(() => run('load'))
</script>

<template>
  <section class="panel stack location-settings">
    <div class="split">
      <div class="row"><span class="tile mint"><Globe2/></span><h2>IP 归属地</h2></div>
      <span v-if="saved" class="badge">{{ saved.custom ? '自定义 API' : 'IP2Location.io' }}</span>
    </div>
    <div v-if="!saved && busy" role="status">正在获取设置…</div>
    <button v-if="!saved && !busy" class="btn" @click="run('load')">重新加载</button>
    <form v-if="saved" autocomplete="off" @submit.prevent="run('save')">
      <fieldset class="stack" :disabled="!!busy">
        <div v-if="saved.unavailable" class="notice warn">已保存的服务配置或密钥不可用，请检查后重新保存。</div>
        <div>
          <label for="loc-source">查询服务</label>
          <select id="loc-source" v-model="draft.custom">
            <option :value="false">IP2Location.io（免费免密钥）</option>
            <option :value="true">自定义 API</option>
          </select>
        </div>
        <div v-if="!draft.custom" class="stack">
          <p>公网 IPv4 按 /24、IPv6 按 /56 网段共享近似结果。自首次查询起缓存 30 天。</p>
          <p v-if="saved.custom" class="notice warn">保存后会删除自定义接口配置及密钥。后续查询将发送给 IP2Location.io。</p>
        </div>
        <template v-else>
          <p>日志和安全监控会自动查询公网客户端 IP。解析详情只查询点击的返回 IP。失败时不会转发给内置服务。</p>
          <div>
            <label for="loc-url">公网 HTTPS 接口地址</label>
            <div class="row">
              <select v-model="draft.method" aria-label="请求方法"><option>GET</option><option>POST</option></select>
              <input id="loc-url" v-model="draft.url" type="url" placeholder="https://api.example.com/lookup?ip={ip}" required spellcheck="false"/>
            </div>
            <small>用 <code>{ip}</code> 表示查询地址，用 <code>{key}</code> 引用密钥。请勿将明文密钥写入模板和脚本。</small>
          </div>
          <div>
            <label for="loc-key">API 密钥（可选）</label>
            <input id="loc-key" v-model="secret" type="password" autocomplete="new-password" :disabled="removeKey"
                   :placeholder="sameTarget ? '已保存，留空沿用' : '仅在服务端保存加密副本'"/>
            <label class="row forget" v-if="sameTarget"><input type="checkbox" v-model="removeKey"/>删除已保存的密钥</label>
            <small v-else-if="saved.hasSecret">接口地址有变化，如仍需密钥，请重新输入。</small>
          </div>
          <div>
            <label for="loc-headers">请求头（每行一项）</label>
            <textarea id="loc-headers" v-model="headerText" rows="2" spellcheck="false" placeholder="Authorization: Bearer {key}"/>
          </div>
          <div v-if="draft.method==='POST'">
            <label for="loc-body">请求正文</label>
            <textarea id="loc-body" v-model="draft.body" rows="3" spellcheck="false" placeholder='{"ip":"{ip}"}'/>
          </div>
          <div class="stack fields">
            <b>JSON 字段映射</b>
            <small>按路径读取。数组从 0 开始，例如 data.0.city。填写响应脚本后，改用脚本返回的结果。</small>
            <div v-for="[key,name,hint] of mappings" :key="key" class="row">
              <label :for="'loc-'+key">{{ name }}</label>
              <input :id="'loc-'+key" v-model.trim="draft.fields[key]" :disabled="!!draft.parse" :placeholder="hint" spellcheck="false"/>
            </div>
          </div>
          <details :open="!!saved.prepare || !!saved.parse">
            <summary>JavaScript 脚本（可选）</summary>
            <div class="stack scripts">
              <small>填写函数体。脚本只能处理输入，服务端向上方接口发送一次请求。请仅使用可信脚本。</small>
              <div>
                <label for="loc-prepare">准备请求</label>
                <textarea id="loc-prepare" v-model="draft.prepare" rows="4" spellcheck="false"
                          placeholder="return { params: { ip: input.ip, time: String(Date.now()) } }"/>
                <small>返回 params、headers 或 body。参数值和正文使用字符串。</small>
              </div>
              <div>
                <label for="loc-parse">解析响应</label>
                <textarea id="loc-parse" v-model="draft.parse" rows="4" spellcheck="false"
                          placeholder="return { city: input.data.location.city }"/>
                <small>可读 input.data、input.text 和 input.ip。返回 country、region、city、as 或 label。</small>
              </div>
            </div>
          </details>
          <div>
            <label for="loc-days">每个 IP 的缓存天数</label>
            <input id="loc-days" v-model.number="draft.cacheDays" type="number" min="0" max="3650" required/>
            <small>默认 0 天，每次重新查询。开启缓存会保存完整公网 IP 和结果，请遵守所选服务的条款。</small>
          </div>
        </template>
        <div>
          <label for="loc-test">测试公网 IP</label>
          <div class="row">
            <input id="loc-test" v-model="testIP" placeholder="输入 IPv4 或 IPv6" spellcheck="false"/>
            <button type="button" class="btn soft" :disabled="!testIP.trim()" @click="run('test')">
              <LoaderCircle v-if="busy==='test'" class="spin"/><Play v-else/>测试
            </button>
          </div>
          <small>用当前表单向选定服务发送一次请求，不保存设置或缓存结果。</small>
        </div>
        <div v-if="result" role="status" class="notice wrap">{{ result }}</div>
        <small v-if="changed">保存后立即切换，并清空之前的归属地缓存。</small>
        <div class="split">
          <button type="button" class="btn" @click="confirmClear=true"><Trash2/>清空缓存</button>
          <div class="actions push">
            <button v-if="changed" type="button" class="btn" @click="reset(saved)">取消</button>
            <button class="btn primary" :disabled="!changed"><Check/>保存设置</button>
          </div>
        </div>
      </fieldset>
    </form>
    <div v-if="error" class="notice danger" role="alert">{{ error }}</div>
    <DialogBox v-if="confirmClear" title="清空归属地缓存" :busy="!!busy" @close="confirmClear=false">
      <div class="stack">
        <p>删除已保存的归属地结果。下次查看时会重新查询。服务设置和 DNS 缓存保持不变。</p>
        <div class="actions">
          <button class="btn" :disabled="!!busy" @click="confirmClear=false">取消</button>
          <button class="btn danger" :disabled="!!busy" @click="run('clear')">确认清空</button>
        </div>
      </div>
    </DialogBox>
  </section>
</template>
<style scoped>
fieldset {margin:0;padding:0;border:0}
form,.row,.fields>div {min-width:0}
.row input:not([type=checkbox]) {flex:1}
.fields {gap:9px}
.fields label {margin:0;width:112px}
.forget {margin:9px 0 0}
summary {cursor:pointer;font-size:14px;font-weight:550}
.scripts {margin-top:14px}
textarea {display:block;width:100%;padding:10px 12px;border:1px solid var(--border);border-radius:10px;resize:vertical;
 color:var(--ink);background:var(--bg);font:13px/1.5 ui-monospace,monospace;overflow-wrap:anywhere}
small {display:block;margin-top:6px;overflow-wrap:anywhere}
</style>
