import { computed, ref, shallowRef, watch, onMounted, onBeforeUnmount } from 'vue'
import { api, booting, bootError, errorText, genericLogin, session, type LoginSettings, type LogItem, type User, type Settings, type Summary } from './api'
import { rollingRange } from './format'

export const pages = {
  overview: '运行概览', analysis: '流量分析', users: '用户管理', ranking: '排行榜',
  logs: '查询日志', runtime: '运行日志', security: '安全监控', settings: '系统设置',
}
export type Page = keyof typeof pages
const hash = ref(location.hash)
export const servers = computed(() => session.value?.servers || [])
export const hasDoH = computed(() => servers.value.some(s => s.hasDoH))
// The security page is remounted on range changes. Keep its selection
// independent of the global server filter and clear it on sign-out.
export const ipServer = ref('')
watch(servers, list => {
  if (list.length === 1) ipServer.value = list[0].serverId
  else if (!list.some(s => s.serverId === ipServer.value)) ipServer.value = ''
}, { immediate: true, flush: 'sync' })
const serverChoice = ref('')
export const selectedServer = computed({
  get: () => servers.value.length === 1 ? servers.value[0].serverId : serverChoice.value,
  set: (id: string) => {
    serverChoice.value = id
    if (!scopeHasDoH.value) selectedUser.value = ''
  },
})
export const scopeHasDoH = computed<boolean>(() => selectedServer.value
  ? !!servers.value.find(s => s.serverId === selectedServer.value)?.hasDoH
  : hasDoH.value)
export function serverName(id: string) {
  return servers.value.find(s => s.serverId === id)?.name || '已移除 · ' + id.slice(0, 6)
}
export const rankingKind = computed(() => {
  if (hash.value === '#ranking/domains' || (hash.value === '#ranking' && !scopeHasDoH.value)) return 'domains'
  if (hash.value === '#ranking/upstreams') return 'upstreams'
  if (hash.value === '#ranking/failures') return 'failures'
  return 'users'
})
export const failureLogs = computed(() => hash.value === '#logs/servfail')
export const page = computed<Page>(() => {
  if (rankingKind.value !== 'users') return 'ranking'
  if (failureLogs.value) return 'logs'
  const key = hash.value.slice(1)
  if (key === 'users' && !hasDoH.value) return 'overview'
  return Object.hasOwn(pages, key) ? key as Page : 'overview'
})
export function go(p: Page | 'logs/servfail') {
  location.hash = p
  // Batch navigation with any filters set by the same click.
  hash.value = location.hash
}
window.addEventListener('hashchange', () => { hash.value = location.hash })
const neutral = computed(() => booting.value || !!bootError.value || (!session.value && genericLogin.value))
watch(neutral, generic => {
  const icon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
  const href = generic ? '/grid.svg' : '/mark.svg'
  if (icon && icon.getAttribute('href') !== href) icon.href = href
}, { immediate: true })
watch([page, session, neutral], () => {
  document.title = neutral.value ? '管理后台 · 登录' : 'mosdns-x · ' + (session.value ? pages[page.value] : '管理登录')
  window.scrollTo(0, 0)
}, { immediate: true })

export const users = shallowRef<User[]>([])
const usersLoaded = ref(false)
watch(session, () => {
  users.value = []
  usersLoaded.value = false
}, { flush: 'sync' })
export const userMap = computed(() => new Map(users.value.map(u => [u.id, u])))
export const settings = shallowRef<Settings>()
export const loginSettings = shallowRef<LoginSettings>()
export const summary = shallowRef<Summary>()
export const range = ref(86400)
export const interval = shallowRef(rollingRange(range.value))
export const previousPeriod = shallowRef<{ range: number; from: number; to: number }>()
export const selectedUser = ref('')
export const selectedDomain = ref('')
export const filtered = computed(() => !!selectedUser.value || !!selectedDomain.value)
export function clearFilters() { selectedUser.value = ''; selectedDomain.value = '' }
export function selectUser(id: string) {
  selectedUser.value = selectedUser.value === id ? '' : id
}
export function selectDomain(domain: string) {
  selectedDomain.value = selectedDomain.value === domain ? '' : domain
}
export function userName(id: string) {
  if (!id) return '-'
  if (!hasDoH.value && !usersLoaded.value) return '历史用户 · ' + id.slice(0, 6)
  return userMap.value.get(id)?.name || '已删除 · ' + id.slice(0, 6)
}
export function inspectLog(entry: LogItem) {
  selectedUser.value = scopeHasDoH.value ? entry.userId : ''
  selectedDomain.value = entry.domain
  go('analysis')
}
export function setPeriod(seconds: number) {
  previousPeriod.value = undefined
  // The range watcher only runs when the duration changes. Reselecting the
  // active preset must refresh both the moving bounds and the data.
  if (range.value === seconds) {
    void refresh()
    return
  }
  range.value = seconds
  interval.value = rollingRange(seconds)
}
export function setCustom(from: number, to: number, drill = false) {
  previousPeriod.value = drill ? previousPeriod.value || { range: range.value, ...interval.value } : undefined
  range.value = 0
  interval.value = { from, to }
}
export function backToPeriod() {
  const last = previousPeriod.value
  if (!last) return
  if (last.range) setPeriod(last.range)
  else setCustom(last.from, last.to)
}
export function queryString(includeFilters = true) {
  const { from, to } = interval.value
  const params = new URLSearchParams({ from: String(from), to: String(to) })
  if (includeFilters) {
    if (selectedServer.value) params.set('serverId', selectedServer.value)
    if (scopeHasDoH.value && selectedUser.value) params.set('userId', selectedUser.value)
    if (selectedDomain.value) params.set('domain', '=' + selectedDomain.value)
  }
  return params
}
export const busy = ref(false)
export const error = ref('')
export const ready = ref(false)
export const refreshed = ref(0)
export const refreshVersion = ref(0)
export const showAddUser = ref(false)
export const message = ref('')
let noticeTimer: number
export function notify(s: string) {
  clearTimeout(noticeTimer)
  message.value = s
  noticeTimer = window.setTimeout(() => { message.value = '' }, 4000)
}

let token = 0
let userGeneration = 0
let pending: AbortController | undefined
export function updateUser(user: User, remove = false) {
  userGeneration++
  if (remove) users.value = users.value.filter(u => u.id !== user.id)
  else if (!userMap.value.has(user.id)) users.value = [user, ...users.value]
  else users.value = users.value.map(u => u.id === user.id ? user : u)
}
export async function loadUsers(signal?: AbortSignal) {
  const rev = ++userGeneration
  const before = session.value
  const data = await api<{ users: User[] }>('users', 'GET', undefined, signal)
  if (!signal?.aborted && rev === userGeneration && before === session.value) {
    users.value = data.users || []
    usersLoaded.value = true
  }
}
// A pure DNS deployment may still have DoH rows from a removed server.
// Resolve those names on demand without blocking the log page.
export async function loadLogUsers(items: LogItem[], signal: AbortSignal) {
  if (hasDoH.value || usersLoaded.value || !items.some(row => row.userId)) return
  await loadUsers(signal)
}
export async function refresh(auto = false) {
  if (!session.value || (auto && busy.value)) return
  const seq = ++token
  pending?.abort()
  pending = new AbortController()
  const signal = pending.signal
  busy.value = true
  if (range.value) {
    const fresh = rollingRange(range.value)
    if (interval.value.to !== fresh.to) interval.value = fresh
  }
  if (!auto) refreshVersion.value++
  if (page.value === 'runtime') {
    // Process history has its own time range and no per-user DNS scope.
    error.value = ''
    busy.value = false
    ready.value = true
    return
  }
  const all = page.value === 'security' || page.value === 'users'
  const recent = rollingRange(3600)
  const query = page.value === 'settings' ? 'from=' + recent.from + '&to=' + recent.to : queryString(!all).toString()
  // Keep credential management available independently of a failed statistics read.
  const loadSummary = async () => {
    if (page.value === 'logs') return
    const view = page.value === 'settings' ? '&view=storage' : page.value === 'users' ? '&view=users' : ''
    const data = await api<Summary>('summary?' + query + view, 'GET', undefined, signal)
    if (seq !== token) return
    for (const k of ['users','domains','failures','upstreams','types','protocols','rcodes','trend','heatmap','caches'] as const) data[k] ??= []
    summary.value = data
  }
  const loadSettings = async () => {
    if (auto && settings.value) return
    const current = settings.value
    const data = await api<Settings>('settings', 'GET', undefined, signal)
    if (seq === token && settings.value === current) settings.value = data
  }
  const loadLoginSettings = async () => {
    if (page.value !== 'settings') return
    const current = loginSettings.value
    const data = await api<LoginSettings>('settings/login', 'GET', undefined, signal)
    if (seq === token && loginSettings.value === current) loginSettings.value = data
  }
  const results = await Promise.allSettled([
    loadSummary(), loadSettings(), loadLoginSettings(), hasDoH.value ? loadUsers(signal) : undefined,
  ])
  if (seq !== token || !session.value) return
  const failed = results.find(r => r.status === 'rejected')
  error.value = failed ? errorText(failed.reason) : ''
  ready.value = (!hasDoH.value || usersLoaded.value) && !!settings.value
  if (!failed) refreshed.value = Math.floor(Date.now() / 1000)
  busy.value = false
}
export function useConsole() {
  let timer: number
  function poll() {
    if (!document.hidden && (page.value === 'overview' || page.value === 'users')) refresh(true)
  }
  watch([page, session, range, () => range.value ? null : interval.value, selectedServer, selectedUser, selectedDomain], () => {
    const loggedIn = !!session.value
    if (!loggedIn || page.value !== 'settings') loginSettings.value = undefined
    if (!loggedIn) {
      token++
      pending?.abort()
      serverChoice.value = ''
      clearFilters()
      settings.value = undefined
      ready.value = false
      showAddUser.value = false
      setPeriod(86400)
      message.value = ''
      busy.value = false
    }
    if (page.value !== 'runtime' && !settings.value) ready.value = false
    summary.value = undefined
    error.value = ''
    if (loggedIn) refresh()
  }, { immediate: true })
  onMounted(() => {
    timer = window.setInterval(poll, 5000)
    document.addEventListener('visibilitychange', poll)
  })
  onBeforeUnmount(() => {
    clearInterval(timer)
    document.removeEventListener('visibilitychange', poll)
    pending?.abort()
  })
}
