import type { Row, UpstreamRow } from './api'

export type RankedRow = Row & { rank: number; label: string }
export const rowsPerPage = 6

// Keep the original rank and denominator when searching within a leaderboard.
export function rankRows<T extends Row>(rows: T[], label: (key: string) => string = key => key) {
  return rows.map((row, index) => ({ ...row, rank: index + 1, label: label(row.name) }))
}

export function rankPage<T extends RankedRow>(rows: T[], query: string, page: number, size = rowsPerPage) {
  const term = query.trim().toLowerCase()
  const matches = term ? rows.filter(row => row.label.toLowerCase().includes(term)) : rows
  const pages = Math.max(1, Math.ceil(matches.length / size))
  const current = Math.min(pages, Math.max(1, page))
  const start = (current - 1) * size
  return { current, pages, count: matches.length, rows: matches.slice(start, start + size) }
}

// The API caps domain lists at 100. Include domains beyond that cap in "other".
export function distribution(rows: RankedRow[], total: number) {
  const top = rows.slice(0, 3)
  const sum = top.reduce((n, row) => n + row.count, 0)
  return { top, sum, rest: Math.max(0, total - sum) }
}

// Canceled requests contribute to count but have no known outcome.
export function failureRate({ success, failed }: UpstreamRow) {
  const completed = success + failed
  if (!completed) return '—'
  const rate = 100 * failed / completed
  return failed && rate < 0.01 ? '< 0.01%' : rate.toFixed(2) + '%'
}
