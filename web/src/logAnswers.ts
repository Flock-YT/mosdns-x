import type { LogAnswer } from './api'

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
