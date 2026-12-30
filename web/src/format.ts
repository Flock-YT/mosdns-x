import type { Listener, Point, StorageHealth } from './api'

export function listenerLabel({ service, network, reverseProxy, protocol, panelMode }: Listener) {
  if (service === 'panel') {
    if (panelMode === 'proxy' || reverseProxy) return 'Web 面板（HTTP · 反向代理）'
    if (panelMode === 'https') return 'Web 面板（HTTPS · 原生证书）'
    if (panelMode === 'lan') return 'Web 面板（HTTP · 局域网直连）'
    return 'Web 面板（HTTP · 仅本机）'
  }
  if (reverseProxy) return 'DNS 查询（HTTP 回源）'
  if (protocol) return 'DNS 查询（' + protocol + '）'
  return network === 'udp' || network === 'unixgram' ? 'DNS 查询（DoH3）' : 'DNS 查询（DoH2）'
}

export function num(n: number) { return n.toLocaleString('zh-CN') }
export function short(n: number) {
  if (n < 1e6) return num(n)
  return Intl.NumberFormat('zh-CN', { notation: 'compact', maximumFractionDigits: 1 }).format(n)
}
export function ms(n: number) { return n > 0 && n < 0.1 ? '< 0.1' : n.toFixed(1) }
export function percent(n: number, total: number) {
  if (!total) return '—'
  return n > 0 && n / total < 0.001 ? '< 0.1%' : (100 * n / total).toFixed(1) + '%'
}
export function size(bytes: number) {
  if (bytes < 0) return '未知'
  const unit = Math.min(4, Math.floor(Math.log2(Math.max(1, bytes)) / 10))
  return num(Number((bytes / 1024 ** unit).toFixed(1))) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][unit]
}
function pad(n: number) { return String(n).padStart(2, '0') }
export function datetime(sec: number) {
  const d = new Date(sec * 1000)
  return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) +
    'T' + pad(d.getHours()) + ':' + pad(d.getMinutes())
}
export function time(sec: number, seconds = false) {
  if (!sec) return '—'
  const stamp = datetime(sec)
  return stamp.slice(11) + (seconds ? ':' + pad(new Date(sec * 1000).getSeconds()) : '')
}
export function date(sec: number, full = false) {
  return sec ? datetime(sec).slice(full ? 0 : 5, 10) : '—'
}
export function stamp(sec: number) { return sec ? date(sec, true) + ' ' + time(sec, true) : '—' }
export function span(from: number, to: number) {
  const multi = date(from, true) !== date(to, true)
  return date(from) + ' ' + time(from) + ' – ' + (multi ? date(to) + ' ' : '') + time(to)
}
export function bucketBounds(points: Point[], index: number, range: { from: number; to: number }) {
  return [
    Math.max(range.from, points[index].time),
    Math.min(range.to, points[index + 1]?.time ?? range.to),
  ] as const
}
export function storageWarnings(health?: StorageHealth) {
  const warnings: string[] = []
  if (!health) return warnings
  if (health.dropped) {
    const last = health.lastDrop ? '最近一次发生在 ' + stamp(health.lastDrop) + '。' : ''
    warnings.push('统计不完整，本次启动后丢失 ' + num(health.dropped) + ' 条记录。' + last)
  }
  if (health.lastError) warnings.push(health.lastError)
  if (health.freeBytes >= 0 && health.freeBytes < 100 * 1024 ** 2) {
    warnings.push('磁盘可用空间不足 100 MiB，请及时清理。')
  }
  return warnings
}
export function period(sec: number) {
  const days = Math.floor(sec / 86400)
  const hours = Math.floor(sec % 86400 / 3600)
  const minutes = Math.floor(sec % 3600 / 60)
  const units = [days && days + ' 天', hours && hours + ' 小时', minutes && minutes + ' 分钟']
  return units.filter(Boolean).join(' ') || '不到 1 分钟'
}
export function rollingRange(seconds: number, timestamp = Date.now()) {
  const to = Math.floor(timestamp / 60000) * 60 + 60
  return { from: to - seconds, to }
}
