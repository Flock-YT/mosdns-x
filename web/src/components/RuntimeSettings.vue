<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { Check, CircleAlert, ScrollText, Trash2 } from '@lucide/vue'
import { api, errorText, session } from '../api'
import { notify, refreshVersion } from '../state'
import { size } from '../format'
import { reduction, type RuntimeSettings, type RuntimeStatus } from '../runtime'
import DialogBox from './DialogBox.vue'

const status = ref<RuntimeStatus>()
const draft = ref<RuntimeSettings>()
const error = ref('')
const busy = ref(false)
const dialog = ref<'clear' | 'save'>()
const locked = computed(() => busy.value || status.value?.readOnly)
const changed = computed(() => {
  const d = draft.value, s = status.value?.settings
  return !!d && !!s && (s.enabled !== d.enabled || s.retentionDays !== d.retentionDays || s.maxSizeMiB !== d.maxSizeMiB)
})
const loss = computed(() => status.value && draft.value ? reduction(status.value.active, draft.value) : '')
const endpoint = 'settings/runtime-logs'
async function load() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const data = await api<RuntimeStatus>(endpoint)
    status.value = data
    draft.value = {...data.settings}
  } catch (e) { error.value = errorText(e) }
  finally { busy.value = false }
}
watch(refreshVersion, () => { if (!changed.value) void load() }, { immediate: true })
async function submit() {
  if (busy.value || !status.value || !draft.value || (status.value.readOnly && dialog.value !== 'clear')) return
  if (loss.value && !dialog.value) { dialog.value = 'save'; return }
  const before = session.value
  busy.value = true
  error.value = ''
  try {
    if (dialog.value === 'clear') {
      await api('runtime-logs/clear', 'POST', {confirm:true})
      if (session.value !== before) return
      status.value.bytes = 0
      status.value.oldest = 0
      notify('已清空运行历史，保留设置不变。')
    } else {
      const data = await api<RuntimeStatus>(endpoint, 'PUT', {
        ...draft.value, version:status.value.version, confirm:dialog.value === 'save',
      })
      if (session.value !== before) return
      status.value = data
      draft.value = {...data.settings}
      notify(data.warning ? '运行日志设置已生效，请检查存储提示。' : '运行日志设置已保存并生效。')
    }
    dialog.value = undefined
  } catch (e) {
    error.value = errorText(e)
    dialog.value = undefined
  } finally { busy.value = false }
}
</script>
<template>
  <form class="panel stack" @submit.prevent="submit">
    <div class="split">
      <div class="row"><span class="tile mint"><ScrollText /></span><h2>运行日志</h2></div>
      <a class="link" href="#runtime">查看历史</a>
    </div>
    <template v-if="status && draft">
      <div class="split">
        <b>记录运行历史</b>
        <button type="button" class="switch" role="switch" aria-label="记录运行历史" :aria-checked="draft.enabled"
          :disabled="locked" @click="draft.enabled=!draft.enabled"><i/></button>
      </div>
      <small>两种模式共用 settings.yaml。关闭后停止新增，已有记录继续按期限和容量清理。终端、文件和 DNS 查询明细各自独立。</small>
      <div class="limits">
        <div><label for="runtime-days">保留天数</label>
          <input id="runtime-days" type="number" v-model.number="draft.retentionDays" min="1" max="3650" :disabled="locked" required /></div>
        <div><label for="runtime-size">容量上限（MiB）</label>
          <input id="runtime-size" type="number" v-model.number="draft.maxSizeMiB" min="1" max="65536" :disabled="locked" required /></div>
      </div>
      <small>已用 {{ size(status.bytes) }}。达到任一限制时，优先清理最早的记录。</small>
      <div v-if="status.readOnly" class="notice warn"><CircleAlert />设置只读。请检查 settings.yaml 和运行目录的写入权限，再重新载入。</div>
      <div v-if="status.warning" class="notice warn"><CircleAlert />{{ status.warning }}</div>
      <div v-if="loss" class="notice warn"><CircleAlert />保存后将{{ loss }}。</div>
      <div class="split">
        <button type="button" class="btn red-text" :disabled="busy" @click="dialog='clear'"><Trash2 />清空运行日志</button>
        <button type="submit" class="btn primary" :disabled="!changed || locked"><Check />保存运行日志设置</button>
      </div>
    </template>
    <div v-if="error" role="alert" class="notice danger"><CircleAlert />{{ error }}</div>
    <button v-if="error || changed || status?.readOnly" class="link" type="button" :disabled="busy" @click="load">
      {{ changed ? '放弃草稿并重新载入' : '重新载入' }}
    </button>
    <DialogBox v-if="dialog" :title="dialog === 'save' ? '确认缩小保留范围' : '清空所有运行日志'" :busy="busy" @close="dialog=undefined">
      <div class="stack">
        <p v-if="dialog==='clear'">将删除两种模式下的全部运行历史。原日志文件、查询明细和设置保持不变。清空后无法恢复。</p>
        <p v-else>保存后将{{ loss }}。已清理的记录无法恢复。</p>
        <div class="actions">
          <button class="btn" type="button" :disabled="busy" @click="dialog=undefined">取消</button>
          <button class="btn danger" type="button" :disabled="busy" @click="submit">{{ dialog==='clear' ? '确认清空' : '确认保存并清理' }}</button>
        </div>
      </div>
    </DialogBox>
  </form>
</template>
<style scoped>
.limits {display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:14px}
.switch {border-radius:20px;background:var(--muted);display:flex;padding:3px;width:44px}
.switch i {background:white;width:19px;height:19px;border-radius:50%;transition:transform .2s}
.switch[aria-checked=true] {background:var(--accent)}
.switch[aria-checked=true] i {transform:translateX(19px)}
</style>
