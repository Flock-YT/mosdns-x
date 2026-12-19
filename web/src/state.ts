import { computed, ref, shallowRef, watch, onMounted, onBeforeUnmount } from 'vue'
import { api, errorText, session, type Client, type Settings, type Summary } from './api'
import { rollingRange } from './format'

export const pages = {
  overview: '运行概览', analysis: '流量分析', clients: '客户端', ranking: '排行榜',
  logs: '查询日志', security: '安全监控', settings: '系统设置',
}
export type Page = keyof typeof pages
const hash = ref(location.hash)
export const rankingKind = computed(() => {
  if (hash.value === '#ranking/domains') return 'domains'
  if (hash.value === '#ranking/failures') return 'failures'
  return 'clients'
})
export const failureLogs = computed(() => hash.value === '#logs/servfail')
export const page = computed<Page>(() => {
  if (rankingKind.value !== 'clients') return 'ranking'
  if (failureLogs.value) return 'logs'
  const key = hash.value.slice(1)
  return Object.hasOwn(pages, key) ? key as Page : 'overview'
})
export function go(p: Page | 'logs/servfail') {
  location.hash = p
  // Batch navigation with any filters set by the same click.
  hash.value = location.hash
}
window.addEventListener('hashchange', () => { hash.value = location.hash })
watch([page, session], () => {
  document.title = 'mosdns-x · ' + (session.value ? pages[page.value] : '管理登录')
  window.scrollTo(0, 0)
}, { immediate: true })

export const clients = shallowRef<Client[]>([])
export const clientMap = computed(() => new Map(clients.value.map(c => [c.id, c])))
export const settings = shallowRef<Settings>()
export const summary = shallowRef<Summary>()
export const range = ref(86400)
export const interval = shallowRef(rollingRange(range.value))
export const previousPeriod = shallowRef<{ range: number; from: number; to: number }>()
export const selectedClient = ref('')
export const selectedDomain = ref('')
export const filtered = computed(() => !!selectedClient.value || !!selectedDomain.value)
export function clearFilters() { selectedClient.value = ''; selectedDomain.value = '' }
export function selectClient(id: string) {
  selectedClient.value = selectedClient.value === id ? '' : id
}
export function selectDomain(domain: string) {
  selectedDomain.value = selectedDomain.value === domain ? '' : domain
}
export function clientName(id: string) {
  return clientMap.value.get(id)?.name || '已删除 · ' + id.slice(0, 6)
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
    if (selectedClient.value) params.set('clientId', selectedClient.value)
    if (selectedDomain.value) params.set('domain', '=' + selectedDomain.value)
  }
  return params
}
export const busy = ref(false)
export const error = ref('')
export const ready = ref(false)
const clientsLoaded = ref(false)
export const refreshed = ref(0)
export const refreshVersion = ref(0)
export const showWizard = ref(false)
export const message = ref('')
let noticeTimer: number
export function notify(s: string) {
  clearTimeout(noticeTimer)
  message.value = s
  noticeTimer = window.setTimeout(() => { message.value = '' }, 4000)
}

let token = 0
let clientGeneration = 0
let pending: AbortController | undefined
export function updateClient(client: Client, remove = false) {
  clientGeneration++
  if (remove) clients.value = clients.value.filter(c => c.id !== client.id)
  else if (!clientMap.value.has(client.id)) clients.value = [client, ...clients.value]
  else clients.value = clients.value.map(c => c.id === client.id ? client : c)
}
export async function loadClients(signal?: AbortSignal) {
  const rev = ++clientGeneration
  const before = session.value
  const data = await api<{ clients: Client[] }>('clients', 'GET', undefined, signal)
  if (rev === clientGeneration && before === session.value) {
    clients.value = data.clients || []
    clientsLoaded.value = true
  }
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
  const all = page.value === 'security' || page.value === 'clients'
  const recent = rollingRange(3600)
  const query = page.value === 'settings' ? 'from=' + recent.from + '&to=' + recent.to : queryString(!all).toString()
  // Keep credential management available independently of a failed statistics read.
  const loadSummary = async () => {
    if (page.value === 'logs') return
    const data = await api<Summary>('summary?' + query, 'GET', undefined, signal)
    if (seq !== token) return
    for (const k of ['clients','domains','failures','types','protocols','rcodes','trend','heatmap','caches'] as const) data[k] ??= []
    summary.value = data
  }
  const loadSettings = async () => {
    if (auto && settings.value) return
    const current = settings.value
    const data = await api<Settings>('settings', 'GET', undefined, signal)
    if (seq === token && settings.value === current) settings.value = data
  }
  const results = await Promise.allSettled([loadSummary(), loadSettings(), loadClients(signal)])
  if (seq !== token || !session.value) return
  const failed = results.find(r => r.status === 'rejected')
  error.value = failed ? errorText(failed.reason) : ''
  ready.value = clientsLoaded.value && !!settings.value
  if (!failed) refreshed.value = Math.floor(Date.now() / 1000)
  busy.value = false
}
export function useConsole() {
  let timer: number
  function poll() {
    if (!document.hidden && (page.value === 'overview' || page.value === 'clients')) refresh(true)
  }
  watch([page, session, range, () => range.value ? null : interval.value, selectedClient, selectedDomain], () => {
    const loggedIn = !!session.value
    if (!loggedIn) {
      token++
      pending?.abort()
      clearFilters()
      clientsLoaded.value = false
      clients.value = []
      settings.value = undefined
      ready.value = false
      showWizard.value = false
      setPeriod(86400)
      message.value = ''
      busy.value = false
    }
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
