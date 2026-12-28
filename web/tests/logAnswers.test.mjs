import { test } from 'node:test'
import assert from 'node:assert/strict'
import { groupAnswers } from '../src/logAnswers.ts'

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
