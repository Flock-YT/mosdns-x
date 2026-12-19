<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  ArrowRight, Check, CircleAlert, Clock3, Copy, KeyRound, MonitorSmartphone,
  ShieldCheck, Link2, LoaderCircle,
} from '@lucide/vue'
import DialogBox from './DialogBox.vue'
import { api, errorText, type Credential } from '../api'
import { clientMap, loadClients, refresh, updateClient } from '../state'
import { stamp } from '../format'
const props = defineProps<{ issued?: Credential }>()
const emit = defineEmits<{close: []}>()
const issued = ref(props.issued)
const step = ref(props.issued ? 2 : 1)
const name = ref(props.issued?.client.name || '')
const error = ref('')
const busy = ref(false)
const copied = ref(false)
const link = ref<HTMLInputElement>()
const checkClose = ref(false)
const active = computed(() => issued.value && clientMap.value.get(issued.value.client.id))
const received = computed(() => !!active.value?.lastSeen)
const state = computed(() => step.value === 3 && received.value ? 4 : step.value)
const titles = ['','添加客户端','配置专属链接','等待首次查询','已收到首次查询']
async function create() {
  if (!name.value.trim() || busy.value) return
  busy.value = true
  try {
    issued.value = await api<Credential>('clients','POST',{name:name.value.trim()})
    updateClient(issued.value.client)
    step.value = 2
    error.value = ''
  } catch (e) { error.value = errorText(e) }
  finally { busy.value = false }
}
async function copy() {
  if (!issued.value) return
  try {
    await navigator.clipboard.writeText(issued.value.url)
    copied.value = true
    error.value = ''
  } catch {
    link.value?.focus()
    link.value?.select()
    error.value = '当前浏览器无法自动复制，请手动复制选中的完整链接。'
  }
}
let timer: number
let checking = false
async function check() {
  if (checking || document.hidden || step.value !== 3 || received.value) return
  checking = true
  try { await loadClients(); error.value = '' }
  catch (e) { error.value = errorText(e) }
  finally { checking = false }
}
onMounted(() => { timer = window.setInterval(check, 3000) })
onBeforeUnmount(() => { clearInterval(timer) })
function close() {
  if (step.value === 2 && !copied.value && !checkClose.value) { checkClose.value = true; return }
  emit('close')
  if (step.value > 1) refresh()
}
</script>
<template>
  <DialogBox :title="titles[state]" :busy="busy" @close="close">
    <div class="stack">
      <ol class="steps">
        <li v-for="(label,i) in ['命名','配置','验证']" :key="label" :class="{ done:step>i }" :aria-current="step===i+1?'step':undefined">
          <Check v-if="state>i+1" :size="15" /><template v-else>0{{ i+1 }}</template> {{ label }}
        </li>
      </ol>
      <div class="tile" :class="{mint:received}"><component :is="[null,MonitorSmartphone,Link2,Clock3,ShieldCheck][state]" :size="23" /></div>
      <div v-if="error" role="alert" class="notice danger"><CircleAlert />{{ error }}</div>
      <form v-if="step===1" class="stack" @submit.prevent="create">
        <div><label for="name">客户端名称</label><input id="name" v-model="name" autofocus placeholder="例如 家中手机" maxlength="64" required /></div>
        <button class="btn primary" :disabled="busy || !name.trim()"><LoaderCircle v-if="busy" class="spin" />生成专属链接<ArrowRight /></button>
      </form>
      <template v-else-if="step===2 && issued">
        <p class="wrap">在「{{ name }}」的加密 DNS 设置中选择 DNS over HTTPS，填入以下完整链接。</p>
        <div class="row">
          <input ref="link" :value="issued.url" readonly aria-label="DoH 专属链接" spellcheck="false" @focus="link?.select()" />
          <button class="btn soft" @click="copy"><Check v-if="copied" /><Copy v-else />{{ copied ? '已复制' : '复制' }}</button>
        </div>
        <div class="notice warn"><KeyRound /><div>链接仅显示一次，持有者均可使用。请妥善保存，泄露后立即重置。</div></div>
        <div v-if="checkClose" class="actions">
          <button class="btn" @click="checkClose=false">继续配置</button>
          <button class="btn danger" @click="close">确认关闭并隐藏链接</button>
        </div>
        <button v-else-if="!active?.enabled" class="btn primary" @click="close">已保存，稍后启用</button>
        <button v-else class="btn primary" @click="step=3;error='';checkClose=false;check()">已配置，验证连接<ArrowRight /></button>
      </template>
      <template v-else-if="!received">
        <div class="row"><LoaderCircle class="spin" /><p class="wrap">请在「{{ name }}」上打开一个新网站。</p></div>
        <details><summary>未收到查询？</summary><p>请检查加密 DNS 设置、链接后缀和服务器证书。</p></details>
        <div class="actions"><button class="btn" @click="step=2">返回链接</button><button class="btn primary" @click="close">稍后查看</button></div>
      </template>
      <template v-else-if="active">
        <div class="notice good"><ShieldCheck />{{ active.name }} · {{ stamp(active.lastSeen) }}</div>
        <button class="btn primary" @click="close">完成</button>
      </template>
    </div>
  </DialogBox>
</template>
<style scoped>
.steps {display:grid;grid-template-columns:repeat(3,1fr);gap:8px;list-style:none}
.steps li {text-align:center;padding-bottom:9px;border-bottom:4px solid var(--line);font-size:13px;color:var(--dim)}
.steps .done {color:var(--blue);font-weight:600;border-color:var(--blue)}
.row .btn {white-space:nowrap}
summary {cursor:pointer;color:var(--blue);font-size:13px}
.tile {width:50px;height:50px;border-radius:17px}
</style>
