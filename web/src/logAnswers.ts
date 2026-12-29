import type { LogAnswer, LogItem } from './api'

// The resolver supplies network prefixes, or 0/0 for an unspecified family.
function ecsRow(label: string, value: string) {
  const family = value.includes(':') ? 'IPv6' : value.includes('.') ? 'IPv4' : ''
  return { label, family, value }
}

export function logEcsRows(details: NonNullable<LogItem['details']>) {
  const rows = []
  if (details.incomingEcs) rows.push(ecsRow('传入 ECS', details.incomingEcs))
  rows.push(ecsRow('转发到上游的 ECS', details.upstreamEcs || (details.forwarded ? '未携带' : '未转发')))
  return rows
}

export function logUpstreams(details: NonNullable<LogItem['details']>) {
  return details.upstreams?.length ? details.upstreams : [details.forwarded ? '未记录' : '未转发']
}

const key = (name: string) => name.toLowerCase().replace(/\.$/, '')

// The answer section isn't necessarily in CNAME order. Follow owner names
// from the question and keep unrelated records out of the displayed chain.
export function groupAnswers(domain: string, answers: LogAnswer[] = []) {
  const aliases = new Map<string, LogAnswer>()
  for (const answer of answers) {
    if (answer.type === 'CNAME') aliases.set(key(answer.name), answer)
  }
  const chain = new Set<LogAnswer>()
  let owner = key(domain)
  while (aliases.has(owner)) {
    const alias = aliases.get(owner)!
    chain.add(alias)
    aliases.delete(owner)
    owner = key(alias.value)
  }
  const addresses: LogAnswer[] = []
  const other: LogAnswer[] = []
  for (const answer of answers) {
    if (chain.has(answer)) continue
    if (key(answer.name) === owner && (answer.type === 'A' || answer.type === 'AAAA')) addresses.push(answer)
    else other.push(answer)
  }
  return { chain: [...chain], addresses, other }
}
