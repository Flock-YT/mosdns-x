export type RuntimeSettings = {
  enabled: boolean
  retentionDays: number
  maxSizeMiB: number
}
export type RuntimeStatus = {
  settings: RuntimeSettings
  active: RuntimeSettings
  version: string
  readOnly?: boolean
  bytes: number
  oldest: number
  dropped: number
  warning?: string
}
export type RuntimePage = {
  items: { time: number; level: 'INFO'|'WARN'|'ERROR'; component: string; message: string }[]
  nextCursor: string
  status: RuntimeStatus
}

export function reduction(before: RuntimeSettings, after: RuntimeSettings) {
  const effects = []
  if (after.retentionDays < before.retentionDays) effects.push('删除 ' + after.retentionDays + ' 天前的日志')
  if (after.maxSizeMiB < before.maxSizeMiB) effects.push('按时间从早到晚清理至 ' + after.maxSizeMiB + ' MiB 以内')
  return effects.join('，')
}
