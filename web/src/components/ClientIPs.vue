<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { ChevronDown, ChevronLeft, ChevronRight, ChevronUp } from '@lucide/vue'
import { api, errorText, type ClientIPPage } from '../api'
import { interval, queryString, refreshVersion, settings, userName, serverName } from '../state'
import { useLocations } from '../locations'
import LocationSource from './LocationSource.vue'
import { num, span } from '../format'

const props = defineProps<{ userId?: string; serverId?: string }>()
// An empty server selection means all non-DoH listeners. An absent
// serverId keeps the independent public IP view, grouped by DoH user.
const nonDoH = computed(() => props.serverId !== undefined)
const expanded = ref('')
const page = ref(1)
const data = shallowRef<ClientIPPage>()
const locations = useLocations(() => data.value?.locationIPs)
const error = ref('')
const pages = computed(() => Math.max(1, Math.ceil((data.value?.total || 0) / 10)))
const retry = ref(0)
watch([interval, refreshVersion, () => props.userId, () => props.serverId], () => { page.value = 1 })
watch([interval, refreshVersion, () => props.userId, () => props.serverId, page, retry], async (_, __, cleanup) => {
  const controller = new AbortController()
  cleanup(() => controller.abort())
  expanded.value = ''
  data.value = undefined
  error.value = ''
  const params = queryString(false)
  params.set('page', String(page.value))
  if (props.userId) params.set('userId', props.userId)
  if (props.serverId) params.set('serverId', props.serverId)
  const route = nonDoH.value ? 'security/non-doh-ips?' : 'security/client-ips?'
  try {
    const result = await api<ClientIPPage>(route + params, 'GET', undefined, controller.signal)
    if (controller.signal.aborted) return
    if (page.value > 1 && !result.items.length) page.value = 1
    else data.value = result
  } catch (e) {
    if (!controller.signal.aborted) error.value = errorText(e)
  }
}, { immediate: true })
</script>

<template>
  <div :class="{sub: userId}">
    <div v-if="error" role="alert" class="cluster red-text">
      {{ error }} <button class="link" @click="retry++">重试</button>
    </div>
    <small v-else-if="!data" role="status">正在读取 IP…</small>
    <template v-else>
      <div v-if="!userId" class="split small period">
        <span>{{ data.from < data.to ? span(data.from, data.to) : '所选时段已超出明细保留期' }}</span>
        <span v-if="settings">{{ settings.logEnabled ? '' : '已停止记录新明细 · ' }}明细保留 {{ settings.logDays }} 天</span>
      </div>
      <LocationSource v-if="Object.keys(locations).length" />
      <small v-if="!data.items.length">{{ nonDoH ? '此时段没有非 DoH 来源 IP 记录' : userId ? '此时段没有公网 IP 记录' : '暂无用户' }}</small>
      <template v-else-if="nonDoH">
        <div class="source small"><span>服务</span><span>来源 IP（含内网）</span><span>访问次数</span></div>
        <div class="source" v-for="row in data.items" :key="row.serverId + '/' + row.ip">
          <b>{{ serverName(row.serverId!) }}</b>
          <span class="client">
            <code>{{ row.ip }}</code>
            <small v-if="row.ip && locations[row.ip]">{{ locations[row.ip] }}</small>
          </span>
          <b class="count">{{ num(row.requests) }} 次</b>
        </div>
      </template>
      <template v-else-if="userId">
        <div class="address small"><span>公网 IP 地址</span><span>请求数</span></div>
        <div class="address" v-for="row in data.items" :key="row.ip">
          <span class="client">
            <code>{{ row.ip }}</code>
            <small v-if="row.ip && locations[row.ip]">{{ locations[row.ip] }}</small>
          </span>
          <b>{{ num(row.requests) }} 次</b>
        </div>
      </template>
      <template v-else>
        <div class="account small"><span>用户</span><span>公网 IP 数</span><span>公网请求数</span></div>
        <template v-for="row in data.items" :key="row.userId">
          <button class="account" :disabled="!row.addresses" :aria-expanded="expanded === row.userId"
                  @click="expanded = expanded === row.userId ? '' : row.userId!">
            <b class="wrap">{{ userName(row.userId!) }}</b>
            <b :class="{count:row.addresses}">{{ num(row.addresses) }} 个</b>
            <span>{{ num(row.requests) }} 次</span>
            <span v-if="row.addresses" class="row action">
              <template v-if="expanded === row.userId">收起<ChevronUp/></template>
              <template v-else>展开<ChevronDown/></template>
            </span>
          </button>
          <ClientIPs v-if="expanded === row.userId" :user-id="row.userId"/>
        </template>
      </template>
      <nav v-if="pages > 1" class="split" :aria-label="nonDoH ? '非 DoH 来源 IP 分页' : userId ? '公网 IP 分页' : '用户分页'">
        <small>共 {{ num(data.total) }} {{ nonDoH ? '条记录' : userId ? '个地址' : '位用户' }} · 第 {{ page }} / {{ pages }} 页</small>
        <div class="cluster">
          <button class="btn" :disabled="page === 1" @click="page--"><ChevronLeft/>上一页</button>
          <button class="btn" :disabled="page === pages" @click="page++">下一页<ChevronRight/></button>
        </div>
      </nav>
    </template>
  </div>
</template>

<style scoped>
.client {display:flex;align-items:baseline;flex-wrap:wrap;gap:2px 10px;min-width:0}
.client > * {min-width:0}
.period {margin-bottom:14px}
.account,.address,.source {display:grid;align-items:center;gap:10px;width:100%;padding:12px 10px;font-size:13px;text-align:right;overflow-wrap:anywhere}
.account {grid-template-columns:minmax(0,2fr) minmax(76px,1fr) minmax(90px,1fr) 76px}
.account > :first-child,.address > :first-child {text-align:left}
.source{grid-template-columns:minmax(0,1fr) minmax(0,1.6fr) minmax(65px,auto);text-align:left}
.source > :last-child{text-align:right}
.source + .source{border-bottom:1px solid var(--line)}
.source.small,.account.small,.sub {background:var(--bg);border-radius:9px}
.account.small,.address.small {font-size:12px;font-weight:550}
button.account,.address+.address {border-bottom:1px solid var(--line)}
.account:hover:not(:disabled),.account[aria-expanded=true] {background:var(--wash);border-radius:9px;border-color:transparent}
.action,.count {color:var(--blue)}
.action {justify-content:flex-end;gap:4px}
.sub {padding:6px 14px 12px;margin:6px 0 12px}
.address {grid-template-columns:minmax(0,1fr) auto;padding:9px 0}
nav {margin-top:14px}
@media(max-width:600px) {
  .account {grid-template-columns:minmax(0,1fr) 68px minmax(70px,1fr) 18px;gap:6px;padding:12px 4px}
  .action {font-size:0;gap:0}
  .sub {padding-inline:10px}
}
</style>
