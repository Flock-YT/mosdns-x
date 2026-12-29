import { test } from 'node:test'
import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { bucketBounds, listenerLabel, storageWarnings } from '../src/format.ts'
import { session } from '../src/api.ts'
import { api as preview } from '../preview/mock.mjs'

test('listener labels distinguish HTTP proxy backends from direct DoH listeners on the same transport', () => {
  for (const network of ['tcp', 'unix']) {
    const panel = { service: 'panel', network }
    const dns = { service: 'dns', network }
    assert.equal(listenerLabel(panel), 'Web 面板')
    assert.equal(listenerLabel({ ...panel, reverseProxy: true }), 'Web 面板（HTTP 回源）')
    assert.equal(listenerLabel(dns), 'DNS 查询（DoH2）')
    assert.equal(listenerLabel({ ...dns, reverseProxy: true }), 'DNS 查询（HTTP 回源）')
  }
  for (const network of ['udp', 'unixgram']) {
    assert.equal(listenerLabel({ service: 'dns', network }), 'DNS 查询（DoH3）')
  }
})

test('public IP drilldown paginates without dropping or duplicating requests', async () => {
  const end = Math.floor(Date.now()/1000)+60
  const path = 'security/client-ips?from=' + (end-86400) + '&to=' + end
  const users = await preview(path)
  const first = users.items[0]
  assert.equal(first.addresses, 23)
  const ips = []
  for (let page=1;page<=3;page++) {
    const data = await preview(path + '&userId=' + first.userId + '&page=' + page)
    assert.equal(data.total, first.addresses)
    assert.equal(data.items.length, page === 3 ? 3 : 10)
    ips.push(...data.items)
  }
  assert.equal(new Set(ips.map(i=>i.ip)).size, 23)
  assert.equal(ips.reduce((n,i)=>n+i.requests,0), first.requests)
  assert.ok(users.items.some(u=>!u.addresses))
})

test('security peaks, overview and trend tooltips use the next bucket or the selected end', () => {
  const points = [{time: 0}, {time: 600}, {time: 1200}]
  const range = {from: 60, to: 1380}
  assert.deepEqual(bucketBounds(points, 0, range), [60, 600])
  assert.deepEqual(bucketBounds(points, 1, range), [600, 1200])
  assert.deepEqual(bucketBounds(points, 2, range), [1200, 1380])
  assert.deepEqual(bucketBounds([{time: 1200}], 0, range), [1200, 1380])
})

test('storage alerts reflect the current response, including low disk and partial logs', () => {
  const healthy = { freeBytes: 100 * 1024 ** 2, dropped: 0, lastDrop: 0, lastError: '' }
  assert.deepEqual(storageWarnings(undefined), [])
  assert.deepEqual(storageWarnings(healthy), [])
  assert.deepEqual(storageWarnings({...healthy, freeBytes: -1}), [])
  const warnings = storageWarnings({...healthy, freeBytes: 0, dropped: 2, lastDrop: 123456, lastError: '读取失败'})
  assert.match(warnings[0], /丢失 2 条记录。最近一次发生在/)
  assert.equal(warnings[1], '读取失败')
  assert.match(warnings[2], /100 MiB/)
  assert.deepEqual(storageWarnings(healthy), [])
})

test('preview log responses include storage on first, next and empty pages', async () => {
  const end = Math.floor(Date.now()/1000) + 60
  const params = '?from=' + (end - 86400) + '&to=' + end
  const first = await preview('logs' + params)
  assert.deepEqual(new Set(first.items.map(row => row.protocol)), new Set(['DoH2', 'DoH3']))
  assert.ok(first.storage.freeBytes > 0)
  assert.ok(first.nextCursor)
  const next = await preview('logs' + params + '&cursor=' + first.nextCursor)
  assert.deepEqual(next.storage, first.storage)
  const empty = await preview('logs' + params + '&domain=not-present.invalid')
  assert.equal(empty.items.length, 0)
  assert.deepEqual(empty.storage, first.storage)
})

test('reapplying a rolling preset refreshes the current minute without loading summary on logs', async t => {
  // Resolve extensionless TS imports the same way as the browser build.
  const hooks = registerHooks({
    resolve(id, context, next) {
      return next(id === './api' || id === './format' ? id + '.ts' : id, context)
    },
  })
  let hash = '#analysis'
  globalThis.location = {
    get hash() { return hash },
    set hash(value) { hash = '#' + value },
  }
  globalThis.document = { title: '' }
  globalThis.window = { addEventListener() {}, scrollTo() {}, setTimeout }
  const state = await import('../src/state.ts')
  hooks.deregister()
  const calls = []
  t.mock.method(globalThis, 'fetch', async path => {
    calls.push(path)
    return Response.json({})
  })
  let now = 86400_000
  t.mock.method(Date, 'now', () => now)
  session.value = {csrf: 'preview', publicURL: ''}
  state.setPeriod(86400)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(calls.filter(url => url.startsWith('/api/v1/summary?')).length, 1)
  assert.equal(state.interval.value.to, 86460)
  calls.length = 0
  now += 60000
  state.setPeriod(86400)
  await new Promise(resolve => setImmediate(resolve))
  assert.ok(calls.includes('/api/v1/summary?from=120&to=86520'))
  calls.length = 0
  state.go('logs')
  const version = state.refreshVersion.value
  state.setPeriod(86400)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(state.refreshVersion.value, version + 1)
  assert.ok(calls.every(url => !url.startsWith('/api/v1/summary?')))
})

test('preview keeps tokens out of the list and supports viewing and changing links without a query', async () => {
  const token = 'example-home_1'
  const {user, url} = await preview('users', 'POST', {name:'新用户', token})
  const path = 'users/'+user.id
  assert.equal(url, 'https://dns.example.invalid:8443/dns-query/'+token)
  assert.equal(user.lastSeen, 0)
  assert.equal((await preview(path+'/reveal','POST')).url, url)
  assert.ok(!JSON.stringify(await preview('users')).includes(token))
  await preview(path,'PATCH',{enabled:false})
  await assert.rejects(preview('users','POST',{name:'重复',token}),/已被使用/)
  await assert.rejects(preview(path+'/reset','POST',{token:'bad/path'}),/Token/)
  assert.equal((await preview(path+'/reveal','POST')).url, url)
  const changed = await preview(path+'/reset','POST',{token:''})
  assert.notEqual(changed.url, url)
  assert.equal(changed.user.enabled, false)
  assert.equal((await preview(path+'/reveal','POST')).url, changed.url)
  await preview(path,'DELETE')
})
