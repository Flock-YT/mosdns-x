<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  Activity, ArrowDown, Server, Check, ChevronLeft, ChevronRight, Globe2, History,
  UsersRound, Search, ShieldCheck, TriangleAlert,
} from '@lucide/vue'
import { userName, go, scopeHasDoH, rankingKind as kind, selectedUser, selectedDomain, selectUser, selectDomain, summary } from '../state'
import { num, percent, short } from '../format'
import { distribution, rankPage, rankRows, rowsPerPage } from '../ranking'
import Empty from '../components/Empty.vue'
import UpstreamTable from '../components/UpstreamTable.vue'
import UserIcon from '../components/UserIcon.vue'

const tabs = [
  { key: 'users', label: '用户', icon: UsersRound, href: '#ranking' },
  { key: 'domains', label: '查询域名', icon: Globe2, href: '#ranking/domains' },
  { key: 'failures', label: '解析失败', icon: TriangleAlert, href: '#ranking/failures' },
  { key: 'upstreams', label: '最频繁的上游', icon: Server, href: '#ranking/upstreams' },
] as const
const data = computed(() => summary.value!)
const isUserRanking = computed(() => kind.value === 'users')
const upstream = computed(() => kind.value === 'upstreams')
const failed = computed(() => kind.value === 'failures')
const selected = computed(() => isUserRanking.value ? selectedUser.value : selectedDomain.value)
const total = computed(() => upstream.value
  ? data.value.upstreams.reduce((n, row) => n + row.count, 0)
  : isUserRanking.value
    ? data.value.users.reduce((n,row)=>n+row.count,0)
    : failed.value ? data.value.failed : data.value.total)
const availableTabs = computed(() => tabs.filter(tab => tab.key !== 'users' || scopeHasDoH.value))
const upstreamRows = computed(() => rankRows(data.value.upstreams))
const rows = computed(() => kind.value === 'upstreams'
  ? upstreamRows.value
  : rankRows(data.value[kind.value], key => isUserRanking.value ? userName(key) : key))
const chart = computed(() => distribution(rows.value, total.value))
const query = ref('')
const page = ref(1)
const size = ref(rowsPerPage)
const result = computed(() => {
  const args = [query.value, page.value, size.value] as const
  if (kind.value === 'upstreams') return { upstream: true, ...rankPage(upstreamRows.value, ...args) } as const
  return { upstream: false, ...rankPage(rows.value, ...args) } as const
})
const sizes = computed(() => [rowsPerPage, 12, 24, 50, 100].filter((n, i, options) =>
  !i || options[i - 1] < rows.value.length || n === size.value))
const scope = computed(() => upstream.value ? '上游' : isUserRanking.value ? '用户' : '域名')
const countTitle = computed(() => failed.value ? '失败次数' : '查询次数')
const heading = computed(() => ['','第一名','前两名','前三名'][chart.value.top.length])
watch(kind, () => { query.value = ''; page.value = 1 })
watch([query, size], () => { page.value = 1 })
watch(() => result.value.pages, max => { page.value = Math.min(page.value, max) })

function choose(key: string) {
  if (upstream.value) query.value = query.value === key ? '' : key
  else if (isUserRanking.value) selectUser(key)
  else selectDomain(key)
}
function logs(key: string) {
  if (isUserRanking.value) selectedUser.value = key
  else selectedDomain.value = key
  go(failed.value ? 'logs/servfail' : 'logs')
}
</script>

<template>
  <section class="panel board" aria-label="请求排行榜">
    <div class="toolbar">
      <nav aria-label="排行分类">
        <a v-for="tab in availableTabs" :key="tab.key" :href="tab.href"
           :aria-current="kind === tab.key ? 'page' : undefined">
          <component :is="tab.icon" :size="18"/>{{ tab.label }}
          <span>{{ num(data[tab.key].length) }}</span>
        </a>
      </nav>
      <div class="search">
        <Search :size="16"/>
        <input v-model="query" type="search" :placeholder="'搜索' + scope" :aria-label="'搜索榜内' + scope" maxlength="255"/>
      </div>
    </div>

    <div v-if="rows.length" class="breakdown">
      <div class="volume">
        <div class="row"><Activity :size="16"/>{{ upstream ? '上游请求量' : failed ? 'SERVFAIL 总量' : isUserRanking ? '用户查询量' : '查询总量' }}</div>
        <b :title="num(total)">{{ short(total) }}</b><small>次</small>
      </div>
      <div class="mix">
        <div class="share">
          <span>{{ heading }}占比 <b>{{ percent(chart.sum, total) }}</b></span>
          <span v-if="chart.rest">其他 {{ percent(chart.rest, total) }}</span>
        </div>
        <div class="ribbon" aria-hidden="true">
          <i v-for="item in chart.top" :key="item.name" :data-rank="item.rank" :style="{flexGrow:item.count}"/>
          <i v-if="chart.rest" :style="{flexGrow:chart.rest}"/>
        </div>
        <div class="legend">
          <button v-for="item in chart.top" :key="item.name" :data-rank="item.rank"
                  :aria-pressed="upstream ? query===item.name : selected===item.name" :aria-label="item.label + ' ' + percent(item.count,total)"
                  :title="item.label+' · '+percent(item.count,total)"
                  @click="choose(item.name)">
            <i/><span>{{ item.label }}</span><small>{{ percent(item.count, total) }}</small>
          </button>
        </div>
      </div>
    </div>

    <Empty v-if="!rows.length" :icon="failed ? ShieldCheck : Activity"
           :title="failed ? '没有解析失败记录' : '暂无排行数据'"/>
    <Empty v-else-if="!result.count" :title="'榜内没有匹配的' + scope">
      <button class="link" @click="query=''">清空搜索</button>
    </Empty>
    <template v-else>
      <UpstreamTable v-if="result.upstream" class="upstream-table" :rows="result.rows" :total="total"/>
      <div v-else class="table" :key="kind">
        <div class="line labels">
          <div class="columns">
            <span>排名</span><span>{{ isUserRanking ? '用户名' : '域名' }}</span>
            <span class="amount">{{ countTitle }} <ArrowDown :size="13"/></span>
            <span class="ratio">{{ failed ? '失败占比' : '查询占比' }}</span>
          </div>
          <span>日志</span>
        </div>
        <div v-for="item in result.rows" :key="item.name" class="line entry" :data-rank="item.rank"
             :class="{active: selected===item.name}">
          <button class="columns" :aria-pressed="selected===item.name"
                  :title="selected===item.name ? '取消筛选' : '筛选' + scope + ' · ' + item.label"
                  @click="choose(item.name)">
            <span class="position">{{ String(item.rank).padStart(2,'0') }}</span>
            <span class="name">
              <UserIcon v-if="isUserRanking" :name="item.label"/>
              <span class="wrap">{{ item.label }}</span><Check v-if="selected===item.name" :size="15"/>
            </span>
            <b class="amount" :title="num(item.count)">{{ short(item.count) }}</b>
            <span class="ratio">
              <span class="meter" aria-hidden="true"><i :style="{width: (total ? 100*item.count/total : 0)+'%'}"/></span>
              <span>{{ percent(item.count,total) }}</span>
            </span>
          </button>
          <button class="icon-btn history" :title="failed ? '查看失败日志' : '查看查询日志'"
                  :aria-label="item.label + (failed ? ' 失败日志' : ' 查询日志')" @click="logs(item.name)">
            <History :size="17"/>
          </button>
        </div>
      </div>
      <div v-if="query.trim() || result.count>rowsPerPage" class="footer">
        <span>{{ query.trim() ? '匹配 ' + num(result.count) + ' 项' : !upstream && !isUserRanking && rows.length===100 ? '前 100 项' : '共 ' + num(result.count) + ' 项' }}</span>
        <div v-if="result.count>rowsPerPage" class="pager">
          <select v-model="size" aria-label="每页条数">
            <option v-for="n in sizes" :key="n" :value="n">每页 {{ n }} 条</option>
          </select>
          <template v-if="result.pages>1">
            <button class="icon-btn" aria-label="上一页" :disabled="page<=1" @click="page--"><ChevronLeft :size="17"/></button>
            <span aria-live="polite">{{ result.current }} / {{ result.pages }}</span>
            <button class="icon-btn" aria-label="下一页" :disabled="page>=result.pages" @click="page++"><ChevronRight :size="17"/></button>
          </template>
        </div>
      </div>
    </template>
  </section>
</template>

<style scoped>
.board {
  --inset: clamp(18px, 2.2vw, 32px);
  --fill: #aab9d9;
  --pale: #d6def0;
  --band: #f3f6ff;
  padding: 0;
  container-type: inline-size;
}
[data-theme=dark] .board {--fill:#8091b4;--pale:#394a67;--band:#1c2a44}
[data-rank="1"] {--fill:#5369eb;--tone:var(--blue);--tint:var(--wash)}
[data-rank="2"] {--fill:#1eb6a1;--tone:var(--teal);--tint:var(--aqua)}
[data-rank="3"] {--fill:#9a77e9;--tone:var(--violet);--tint:var(--lilac)}
.toolbar,nav,nav a,.search,.share,.legend,.legend button,.ribbon,.name,.ratio,.footer,.pager {
  display:flex;align-items:center;min-width:0
}
.toolbar,.footer {justify-content:space-between;gap:14px;padding:0 var(--inset)}
.toolbar {border-bottom:1px solid var(--line)}
nav {gap:clamp(14px,3.5cqw,44px)}
nav a {
  color:var(--dim);font-weight:570;white-space:nowrap;gap:8px;position:relative;
  padding:22px 1px;font-size:15px
}
nav a span {
  background:var(--bg);border-radius:7px;padding:2px 7px;
  font-size:12px;line-height:1.4;font-weight:600
}
nav a:hover,nav a[aria-current] {color:var(--blue)}
nav a[aria-current] span {background:var(--wash)}
nav a[aria-current]::after {content:'';position:absolute;inset:auto 0 -1px;height:3px;border-radius:3px 3px 0 0;background:var(--accent)}
.search {position:relative;width:clamp(164px,24cqw,272px)}
.search svg {position:absolute;left:12px;color:var(--muted);pointer-events:none}
.search input[type=search] {padding:8px 12px 8px 36px;min-height:36px;background:var(--bg);border-color:transparent;font-size:13px}
.search input:focus {background:var(--paper);border-color:var(--blue)}
.breakdown {
  margin:var(--inset);display:grid;align-items:center;grid-template-columns:26% minmax(0,1fr);
  border-radius:14px;background:linear-gradient(112deg,var(--band),color-mix(in srgb,var(--band) 62%,var(--paper)));
  padding:21px clamp(18px,3cqw,38px)
}
.volume {min-width:0;line-height:1.25}
.volume .row {color:var(--dim);font-size:13px;gap:7px;margin-bottom:8px;font-weight:550}
.volume svg {color:var(--blue)}
.volume b {font-size:clamp(26px,3.7cqw,38px);letter-spacing:-1px;font-weight:650;overflow-wrap:anywhere}
.volume small {margin-left:5px}
.mix {min-width:0;border-left:1px solid var(--line);padding-left:clamp(16px,3.6cqw,48px)}
.share {justify-content:space-between;gap:8px;color:var(--dim);font-size:12px}
.share span:first-child {font-size:13px;color:var(--ink);font-weight:530}
.share b {font-size:16px;margin-left:4px;letter-spacing:-.3px}
.ribbon {gap:3px;margin:10px 0 11px;height:14px;border-radius:5px;overflow:hidden}
.ribbon i {min-width:2px;height:100%;background:var(--pale)}
.ribbon i[data-rank],.legend i,.meter i {background:var(--fill)}
.legend {gap:clamp(12px,2.6cqw,32px)}
.legend button {gap:7px;font-size:12px;color:var(--dim)}
.legend button:not(:only-child) {max-width:40%}
.legend small {display:none}
.legend button:hover,.legend button[aria-pressed=true] {color:var(--blue);text-decoration:underline}
.legend i {width:8px;height:8px;flex-shrink:0;border-radius:50%}
.legend span {overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.upstream-table {margin:0 var(--inset) 14px}
.table {margin:0 calc(var(--inset) - 10px);animation:enter .2s}
.table:last-child {padding-bottom:12px}
.line {display:grid;grid-template-columns:minmax(0,1fr) 42px;gap:clamp(8px,2cqw,24px);align-items:center;padding:0 10px}
.columns {display:grid;align-items:center;min-width:0;grid-template-columns:44px minmax(0,1.1fr) minmax(88px,.38fr) minmax(0,1.2fr);gap:clamp(14px,2.6cqw,40px);text-align:left}
.labels {color:var(--dim);font-size:12px;min-height:34px;margin-bottom:4px}
.labels > span,.columns > :first-child {text-align:center}
.entry {border-radius:12px;position:relative;transition:background-color .16s}
.entry + .entry::before {content:'';position:absolute;inset:0 10px auto;height:1px;background:var(--line);opacity:.68}
.entry:hover,.entry.active {background:var(--wash)}
.entry.active .name {color:var(--blue)}
.entry .columns {min-height:60px;padding-block:12px;border-radius:7px}
.position {justify-self:center;font-size:13px;font-weight:600;line-height:27px;min-width:31px;padding:0 3px;color:var(--tone,var(--muted));background:var(--tint,transparent);border-radius:8px}
.name {gap:12px;font-weight:570}
.name .wrap {display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden}
.name :deep(.tile) {width:34px;height:34px;border-radius:11px}
.amount {text-align:right;white-space:nowrap}
.amount svg {vertical-align:-2px}
b.amount {font-size:15px;letter-spacing:-.2px}
.ratio {gap:12px}
.ratio span:last-child {color:var(--dim);width:62px;text-align:right;font-size:13px;font-weight:530;white-space:nowrap}
.meter {flex:1;min-width:0;height:8px;border-radius:5px;background:color-mix(in srgb,var(--line) 67%,var(--paper));overflow:hidden}
.meter i {display:block;min-width:2px;height:100%;border-radius:inherit;transition:width .25s}
.history {justify-self:center;color:var(--dim);height:36px}
.history:hover:not(:disabled) {background:var(--paper);color:var(--blue)}
.footer {border-top:1px solid var(--line);min-height:55px;margin-top:9px;padding-block:8px;color:var(--dim);font-size:12px}
.pager {gap:8px;white-space:nowrap;flex-shrink:0;font-weight:550}
.pager select {min-height:32px;background:var(--paper);border-color:var(--line);padding:4px 6px;font-size:12px;border-radius:9px}
.pager button {border:1px solid var(--line);height:32px;width:32px}
.pager button:disabled {opacity:.35}
@container (max-width:880px) {
  .toolbar {flex-wrap:wrap;gap:0}
  .search {width:100%;margin-block:10px}
  nav {width:100%;justify-content:space-between;gap:6px;flex-wrap:wrap}
}
@container (max-width:540px) {
  nav a svg, nav a span {display:none}
}
@container (max-width:720px) {
  nav {gap:15px}
  nav a {font-size:14px;gap:5px}
  .columns {grid-template-columns:35px minmax(0,1fr) 84px minmax(0,1fr);gap:12px}
  .ratio {gap:6px}
  .ratio span:last-child {width:54px}
}
@container (max-width:620px) {
  .toolbar {display:block;padding:0 15px;border:0}
  nav {justify-content:space-between;border-bottom:1px solid var(--line);gap:6px}
  nav a {font-size:13px;padding-block:16px}
  nav a span {font-size:11px;padding:2px 5px}
  .search {margin-top:16px;width:100%}
  .search input[type=search] {font-size:16px;min-height:40px}
  .breakdown {margin:14px;padding:15px 16px;display:block}
  .volume {display:flex;align-items:center;gap:5px}
  .volume .row {margin:0 auto 0 0;font-size:12px}
  .volume b {font-size:22px}
  .volume small {margin-left:0}
  .mix {border:0;padding:0;margin-top:9px}
  .share span:first-child,.share b {font-size:12px}
  .ribbon {height:10px;margin:8px 0}
  .legend {display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}
  .legend button:not(:only-child) {max-width:100%}
  .legend button {gap:4px;font-size:11px}
  .legend i {width:6px;height:6px}
  .labels {display:none}
  .table {margin:0 5px}
  .line {padding:0 6px;grid-template-columns:minmax(0,1fr) 40px;gap:4px}
  .entry .columns {grid-template-columns:30px minmax(0,1fr) auto;gap:5px 8px;min-height:69px}
  .position {grid-row:1/3;font-size:12px;min-width:26px}
  .name {gap:5px;font-size:13px}
  .name :deep(.tile) {background:none;width:19px;height:20px}
  .name :deep(svg) {width:16px}
  .ratio {grid-column:2/4;gap:8px}
  .ratio span:last-child {font-size:12px;width:auto}
  .meter {height:5px}
  b.amount {font-size:13px}
  .footer {flex-wrap:wrap;padding-inline:14px;gap:6px;justify-content:center;padding-block:12px}
  .pager {gap:12px}
}
@container (max-width:410px) {
  nav a svg {display:none}
  .legend small {display:inline;font-size:11px}
  .legend span {display:none}
}
@container (max-width:335px) {
  nav a span {display:none}
  .volume svg {display:none}
  .name {font-size:12px}
  .line {padding-inline:4px;gap:0}
}
</style>
