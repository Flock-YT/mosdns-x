import { ref, shallowRef } from 'vue'

export type Server = { serverId: string; name: string; hasDoH: boolean }
export type Listener = { serverId?: string; protocol?: string; service: 'panel' | 'dns'; panelMode?: 'local' | 'lan' | 'https' | 'proxy'; network: string; addr: string; reverseProxy?: boolean }
export type Session = { locationSource?: 'builtin' | 'custom'; csrf: string; publicURL: string; listeners: Listener[]; servers: Server[] }
export type User = { id: string; name: string; enabled: boolean; createdAt: number; lastSeen: number }
export type Credential = { user: User; url: string }
export type Settings = { logDays: number; statsDays: number; logEnabled: boolean }
export type LoginSettings = { generic: boolean }
export type Audit = { time: number; action: string; detail: string }
export type Row = { name: string; count: number }
export type Point = { time: number; total: number; failed: number; rejected: number }
export type StorageHealth = { bytes: number; freeBytes: number; dropped: number; lastError: string; lastDrop: number }
export type UpstreamRow = Row & { success: number; failed: number; avgMs: number }
export type Summary = {
  upstreams: UpstreamRow[]
  liveQps: number
  total: number; active: number; failed: number; rejected: number; malformed: number
  avgMs: number; p95Ms: number
  trend: Point[]
  users: Row[]; domains: Row[]; failures: Row[]; types: Row[]; rcodes: Row[]; protocols: Row[]
  heatmap: { day: number; hour: number; count: number }[]
  caches: { name: string; queries: number; hits: number; lazyHits: number }[]
  storage: StorageHealth
}
export type LogAnswer = { name: string; type: string; value: string; ttl: number }
export type LogItem = {
  details?: {
    clientIp?: string; incomingEcs?: string; upstreamEcs?: string; forwarded?: boolean; upstreams?: string[]
    cacheHit: boolean; answers?: LogAnswer[]
  }
  time: number; serverId: string; userId: string; domain: string; type: string; rcode: string; protocol: string; latencyMs: number
}
export type LogPage = { locationIPs?: string[]; items: LogItem[]; nextCursor: string; storage: StorageHealth }
export type ClientIPPage = {
  locationIPs?: string[]
  items: { serverId?: string; userId?: string; ip?: string; addresses: number; requests: number }[]
  total: number; from: number; to: number; storage: StorageHealth
}

export const session = shallowRef<Session | null>(null)
// A proxy can drop the response header. Only show branding on an explicit opt-in.
export const genericLogin = ref(true)
export const booting = ref(true)
export const bootError = ref('')
export function errorText(e: unknown) {
  return e instanceof Error ? e.message : '操作未完成，请稍后重试。'
}

export async function api<T>(path: string, method = 'GET', body?: unknown, abort?: AbortSignal, onHeaders?: (h: Headers) => void): Promise<T> {
  const headers = new Headers({ Accept: 'application/json' })
  const started = session.value
  if (method !== 'GET' && started) headers.set('X-CSRF-Token', started.csrf)
  if (body !== undefined) headers.set('Content-Type', 'application/json')
  const controller = new AbortController()
  const stop = () => controller.abort()
  const timer = window.setTimeout(stop, 30000)
  abort?.addEventListener('abort', stop, { once: true })
  try {
    const response = await fetch('/api/v1/' + path, {
      method, credentials: 'same-origin', signal: controller.signal, headers,
      body: JSON.stringify(body), cache: 'no-store', redirect: 'error',
    })
    const data = response.status === 204 ? {} : await response.json()
    const signedOut = response.status === 401 && path !== 'login'
    if (started === session.value && (signedOut || (path === 'logout' && response.ok))) {
      genericLogin.value = response.headers.get('X-Login-Style') !== 'default'
      if (signedOut) session.value = null
    }
    if (!response.ok) {
      if (path === 'session' && signedOut) return null as T
      if (path === 'login' && genericLogin.value) {
        if (response.status === 401) throw new Error('账号或密码不正确')
        if (response.status === 429) throw new Error('尝试次数过多，请一分钟后重试')
        throw new Error('暂时无法登录，请稍后重试。')
      }
      throw new Error(data?.error || '请求失败（HTTP ' + response.status + '）')
    }
    if (!controller.signal.aborted && session.value === started) onHeaders?.(response.headers)
    return data
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') {
      throw new Error('请求超时，请刷新确认操作结果。')
    }
    if (e instanceof TypeError || e instanceof SyntaxError) {
      if (path === 'login' && genericLogin.value) throw new Error('暂时无法连接，请稍后重试。')
      throw new Error('暂时无法连接管理服务，请检查网络或代理设置。')
    }
    throw e
  } finally {
    abort?.removeEventListener('abort', stop)
    clearTimeout(timer)
  }
}

export async function initSession() {
  booting.value = true
  bootError.value = ''
  const before = session.value
  try {
    const current = await api<Session | null>('session')
    if (session.value === before) session.value = current
  } catch { bootError.value = '暂时无法连接，请稍后重试。' }
  finally { booting.value = false }
}
