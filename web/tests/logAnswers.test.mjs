import { test } from 'node:test'
import assert from 'node:assert/strict'
import { groupAnswers, logEcsRows, logUpstreams } from '../src/logAnswers.ts'

test('upstream list distinguishes cache, older logs, and parallel dispatches', () => {
  assert.deepEqual(logUpstreams({cacheHit:true}), ['未转发'])
  assert.deepEqual(logUpstreams({forwarded:true}), ['未记录'])
  const upstreams = ['dns.example.com:443', '[2001:db8::1]:53']
  assert.deepEqual(logUpstreams({forwarded:true,upstreams}), upstreams)
  assert.deepEqual(logUpstreams({cacheHit:true,upstreams}), upstreams)
})

test('omit missing incoming ECS even with a client IP and a plugin-added upstream prefix', () => {
  const details = { clientIp: '192.0.2.17', forwarded: true, upstreamEcs: '2001:db8::/56' }
  assert.deepEqual(logEcsRows(details), [
    { label: '转发到上游的 ECS', family: 'IPv6', value: '2001:db8::/56' },
  ])
  assert.deepEqual(logEcsRows({cacheHit:true}), [{label:'转发到上游的 ECS', family:'', value:'未转发'}])
  assert.deepEqual(logEcsRows({forwarded:true}), [{label:'转发到上游的 ECS', family:'', value:'未携带'}])
})

test('label each ECS by its own address family and preserve explicit zero prefixes', () => {
  const v4 = '192.0.2.128/25', v6 = '2001:db8:1234:abcd::/64'
  for (const [incomingEcs, upstreamEcs, source, dest] of [
    [v4, v6, 'IPv4', 'IPv6'], [v6, v4, 'IPv6', 'IPv4'],
    ['0.0.0.0/0', '::/0', 'IPv4', 'IPv6'], ['0/0', '::ffff:192.0.2.0/120', '', 'IPv6'],
  ]) {
    assert.deepEqual(logEcsRows({ incomingEcs, upstreamEcs, forwarded: true }), [
      { label: '传入 ECS', family: source, value: incomingEcs },
      { label: '转发到上游的 ECS', family: dest, value: upstreamEcs },
    ])
  }
})

test('follow aliases by owner and preserve each TTL, including zero', () => {
  const first = {name:'WWW.Example.', type:'CNAME', value:'CDN.example.', ttl:300}
  const second = {name:'cdn.example.', type:'CNAME', value:'edge.example.', ttl:60}
  const a = {name:'edge.example.', type:'A', value:'192.0.2.1', ttl:0}
  const aaaa = {name:'edge.example.', type:'AAAA', value:'2001:db8::1', ttl:42}
  const extra = {...a, name:'other.example.'}
  assert.deepEqual(groupAnswers('www.example', [a, second, extra, first, aaaa]), {
    chain:[first, second], addresses:[a, aaaa], other:[extra],
  })
})

test('missing answers and cyclic aliases terminate without inventing addresses', () => {
  assert.deepEqual(groupAnswers('example'), {chain:[], addresses:[], other:[]})
  const loop = {name:'example.', type:'CNAME', value:'example.', ttl:1}
  assert.deepEqual(groupAnswers('example', [loop]), {chain:[loop], addresses:[], other:[]})
})
