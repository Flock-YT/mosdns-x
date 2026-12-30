<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowLeft, CalendarDays, CalendarClock, X, FilterX, UserRound, Globe2 } from '@lucide/vue'
import {
  page, rankingKind, interval, range, previousPeriod, backToPeriod, setPeriod, setCustom, selectedUser, selectedDomain,
  clearFilters, filtered, userName, settings, selectedServer,
} from '../state'
import ServerSelect from './ServerSelect.vue'
import { datetime, span } from '../format'
import DialogBox from './DialogBox.vue'

const presets = [3600, 86400, 86400 * 7, 86400 * 30]
const show = ref(false)
const start = ref('')
const end = ref('')
const usesLogRetention = computed(() => page.value === 'logs' || rankingKind.value === 'upstreams')
const retention = computed(() => usesLogRetention.value ? settings.value?.logDays : settings.value?.statsDays)
const outside = computed(() => retention.value && interval.value.from < Math.floor(Date.now()/1000) - retention.value * 86400)
const invalid = computed(() => {
  const a = Date.parse(start.value), b = Date.parse(end.value)
  if (!Number.isFinite(a) || !Number.isFinite(b) || a < 0) return '请输入有效的起止时间。'
  if (a >= b) return '结束时间应晚于开始时间。'
  if (b > Date.now() + 60000) return '结束时间不能晚于当前时间。'
  return ''
})
function open() {
  start.value = datetime(interval.value.from)
  end.value = datetime(interval.value.to)
  show.value = true
}
function submit() {
  if (invalid.value) return
  setCustom(Date.parse(start.value)/1000, Date.parse(end.value)/1000)
  show.value = false
}
</script>
<template>
  <div class="scope">
    <div class="split">
      <div class="cluster period">
        <ServerSelect v-if="page!=='security' && page!=='users'" v-model="selectedServer" />
        <span class="cluster">
          <button v-if="previousPeriod" class="link" @click="backToPeriod"><ArrowLeft :size="15" />返回原时段</button>
          <CalendarDays v-else />{{ span(interval.from, interval.to) }}
        </span>
      </div>
      <div class="picker" role="group" aria-label="查询时段">
        <button v-for="(item, i) in presets" :key="item" :aria-pressed="range===item" @click="setPeriod(item)">
          {{ ['1 小时','24 小时','7 天','30 天'][i] }}
        </button>
        <button :aria-pressed="range===0" @click="open"><CalendarClock :size="14" /> 自定义</button>
      </div>
    </div>
    <div v-if="page!=='security' && page!=='users' && filtered" class="cluster filters">
      <button v-if="selectedUser" class="tag" @click="selectedUser=''"><UserRound :size="15" />{{ userName(selectedUser) }}<X :size="14" /></button>
      <button v-if="selectedDomain" class="tag" @click="selectedDomain=''"><Globe2 :size="15" />{{ selectedDomain }}<X :size="14" /></button>
      <button class="link" @click="clearFilters"><FilterX :size="15" />清除筛选</button>
    </div>
    <div v-if="outside || (usesLogRetention && settings && !settings.logEnabled)" class="small query-note">
      <span v-if="usesLogRetention && !settings?.logEnabled">已停止记录新明细。 </span>
      <span v-if="outside">{{ usesLogRetention ? '明细' : '统计' }}仅保留最近 {{ retention }} 天</span>
      <a class="link" href="#settings">调整保留期限</a>
    </div>
  </div>
  <DialogBox v-if="show" title="自定义时段（本地时间）" @close="show=false">
    <form class="stack" @submit.prevent="submit">
      <div><label for="date-from">开始时间</label><input id="date-from" v-model="start" type="datetime-local" required></div>
      <div><label for="date-to">结束时间（不含）</label><input id="date-to" v-model="end" type="datetime-local" required></div>
      <p v-if="invalid" class="red-text">{{ invalid }}</p>
      <button class="btn primary" :disabled="!!invalid">应用时段</button>
    </form>
  </DialogBox>
</template>
<style scoped>
.period {font-size:13px;color:var(--dim);gap:8px}
.picker {background:var(--line);gap:1px}
.picker button{white-space:nowrap;display:inline-flex;align-items:center;justify-content:center;gap:5px}
.filters,.query-note {margin-top:10px}
.filters .tag {overflow-wrap:anywhere;max-width:100%;background:var(--paper);box-shadow:var(--shadow);border:1px solid var(--border);font-size:13px;padding:6px 9px}
.query-note .link {font-size:12px;margin-left:4px}
@media(max-width:700px){
 .period {font-size:12px}
 .picker {width:100%}
 .picker button {flex:1;padding-inline:3px}
 .split {gap:8px}
}
@media(max-width:375px){.picker svg{display:none}}
</style>
