<script setup lang="ts">
import { ref, watch, onBeforeUnmount } from 'vue'
import { Search, FilterX, ChevronLeft, ChevronRight, LoaderCircle, CircleAlert } from '@lucide/vue'
import { api, errorText } from '../api'
import { refreshVersion } from '../state'
import { size, stamp } from '../format'
import type { RuntimePage } from '../runtime'
import Empty from '../components/Empty.vue'

const from = ref(''), to = ref(''), level = ref(''), component = ref(''), keyword = ref('')
const data = ref<RuntimePage>()
const error = ref('')
const loading = ref(false)
const trail = ref([''])
let params = new URLSearchParams()
let pending: AbortController | undefined

async function load(cursors=['']) {
  pending?.abort()
  const ctrl = pending = new AbortController()
  loading.value = true
  error.value = ''
  const query = new URLSearchParams(params)
  query.set('cursor', cursors[cursors.length - 1])
  try {
    const page = await api<RuntimePage>('runtime-logs?' + query, 'GET', undefined, ctrl.signal)
    if (ctrl.signal.aborted) return
    data.value = page
    trail.value = cursors
  } catch (e) {
    if (!ctrl.signal.aborted) { error.value = errorText(e); data.value = undefined }
  } finally { if (!ctrl.signal.aborted) loading.value = false }
}
function search() {
  params = new URLSearchParams({ level:level.value, component:component.value.trim(), q:keyword.value.trim() })
  if (from.value) params.set('from', String(Date.parse(from.value) / 1000))
  if (to.value) params.set('to', String(Date.parse(to.value) / 1000 + 60))
  load()
}
function reset() {
  from.value = to.value = component.value = keyword.value = level.value = ''
  search()
}
watch(refreshVersion, () => load(), {immediate:true})
onBeforeUnmount(() => pending?.abort())
</script>
<template>
  <section class="panel stack">
    <div class="split">
      <div class="cluster">
        <h2>服务与插件事件</h2>
        <span v-if="data" class="badge" :class="{muted:!data.status.active.enabled}">{{ data.status.active.enabled ? '记录中' : '已暂停' }}</span>
      </div>
      <a class="link" href="#settings">管理保留策略</a>
    </div>
    <div v-if="data" class="cluster small">
      <span>{{ size(data.status.bytes) }} / {{ data.status.active.maxSizeMiB }} MiB</span>
      <span>最多保留 {{ data.status.active.retentionDays }} 天</span>
      <span v-if="data.status.oldest">最早记录 {{ stamp(data.status.oldest / 1000) }}</span>
    </div>
    <div v-if="data && (data.status.dropped || data.status.warning)" class="notice warn" role="alert">
      <CircleAlert /><span><template v-if="data.status.dropped">本次启动后有 {{ data.status.dropped }} 条记录未写入。</template>{{ data.status.warning }}</span>
    </div>
    <form class="cluster" @submit.prevent="search">
      <div><label for="runtime-from">起始时间</label><input id="runtime-from" v-model="from" type="datetime-local" :max="to || undefined" /></div>
      <div><label for="runtime-to">结束时间</label><input id="runtime-to" v-model="to" type="datetime-local" :min="from || undefined" /></div>
      <div><label for="runtime-level">级别</label><select v-model="level" id="runtime-level">
        <option value="">全部</option><option>INFO</option><option>WARN</option><option>ERROR</option>
      </select></div>
      <div class="grow"><label for="runtime-component">组件或插件</label><input id="runtime-component" type="search" v-model="component" placeholder="完整名称" maxlength="96" /></div>
      <div class="grow"><label for="runtime-search">消息关键词</label><input id="runtime-search" type="search" v-model="keyword" placeholder="如 upstream" maxlength="128" /></div>
      <button class="btn primary"><Search />查询</button>
      <button type="button" class="icon-btn" aria-label="重置条件" title="重置条件" @click="reset"><FilterX /></button>
    </form>
    <div v-if="error" class="notice danger" role="alert"><CircleAlert />{{ error }}</div>
    <div v-else-if="loading" role="status" class="notice"><LoaderCircle class="spin" />正在读取运行日志…</div>
    <template v-else-if="data">
      <Empty v-if="!data.items.length" title="没有匹配的运行日志" />
      <div v-else>
        <div class="entry headings"><span>时间 ↓</span><span>级别</span><span>组件或插件</span><span>消息</span></div>
        <div class="entry" v-for="(item,i) in data.items" :key="i">
          <small>{{ stamp(item.time / 1000) }}</small>
          <span class="tag" :class="item.level">{{ item.level }}</span>
          <button type="button" class="link wrap" @click="component=item.component;search()">{{ item.component }}</button>
          <span>{{ item.message }}</span>
        </div>
      </div>
      <div v-if="trail.length>1 || data.items.length" class="split">
        <small>第 {{ trail.length }} 页 · 本页 {{ data.items.length }} 条</small>
        <div class="cluster">
          <button type="button" class="btn" :disabled="trail.length===1" @click="load(trail.slice(0,-1))"><ChevronLeft />上一页</button>
          <button type="button" class="btn" :disabled="!data.nextCursor" @click="load([...trail,data.nextCursor])">下一页<ChevronRight /></button>
        </div>
      </div>
    </template>
  </section>
</template>
<style scoped>
form {align-items:end}
form .grow {min-width:min(100%,145px)}
.entry {display:grid;grid-template-columns:150px 80px minmax(100px,1fr) 2fr;gap:12px;padding:12px 8px;align-items:center;border-top:1px solid var(--line);overflow-wrap:anywhere;font-size:13px}
.headings {background:var(--bg);border-radius:8px;color:var(--dim);border:0;font-weight:550}
.entry .tag, .entry .link {justify-self:start;max-width:100%}
.WARN {color:var(--orange);background:var(--sand)}
.ERROR {color:var(--red);background:var(--rose)}
@media(max-width:780px){
  .entry {display:flex;flex-wrap:wrap;gap:8px}
  .entry span:last-child {flex-basis:100%}
  .headings {display:none}
  form > div {max-width:100%}
  form > div:nth-child(-n+2) {flex:1 1 186px;min-width:0}
  input[type=datetime-local] {min-width:0;max-width:100%}
}
</style>
