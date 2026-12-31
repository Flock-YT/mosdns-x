import { test } from 'node:test'
import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { bucketBounds, listenerLabel, storageWarnings } from '../src/format.ts'
import { effectScope, nextTick, ref } from 'vue'
import { session, genericLogin, booting, bootError } from '../src/api.ts'
import { api as preview, genericLogin as previewLogin } from '../preview/mock.mjs'

test('listener labels distinguish HTTP proxy backends from direct DoH listeners on the same transport', () => {
  for (const network of ['tcp', 'unix']) {
    const panel = { service: 'panel', network }
    const dns = { service: 'dns', network }
    assert.equal(listenerLabel(panel), 'Web 面板（HTTP · 仅本机）')
    assert.equal(listenerLabel({ ...panel, panelMode: 'proxy' }), 'Web 面板（HTTP · 反向代理）')
    assert.equal(listenerLabel({ ...panel, reverseProxy: true }), 'Web 面板（HTTP · 反向代理）')
    assert.equal(listenerLabel(dns), 'DNS 查询（DoH2）')
    assert.equal(listenerLabel({ ...dns, reverseProxy: true }), 'DNS 查询（HTTP 回源）')
  }
  const direct = { service: 'panel', network: 'tcp' }
  assert.equal(listenerLabel({ ...direct, panelMode: 'local' }), 'Web 面板（HTTP · 仅本机）')
  assert.equal(listenerLabel({ ...direct, panelMode: 'lan' }), 'Web 面板（HTTP · 局域网直连）')
  assert.equal(listenerLabel({ ...direct, panelMode: 'https' }), 'Web 面板（HTTPS · 原生证书）')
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
  assert.deepEqual(new Set(first.items.map(row => row.protocol)), new Set(['DoH2', 'DoH3', 'UDP', 'TCP']))
  assert.ok(first.storage.freeBytes > 0)
  assert.ok(first.nextCursor)
  const next = await preview('logs' + params + '&cursor=' + first.nextCursor)
  assert.deepEqual(next.storage, first.storage)
  const empty = await preview('logs' + params + '&domain=not-present.invalid')
  assert.equal(empty.items.length, 0)
  assert.deepEqual(empty.storage, first.storage)
})

async function loadDashboard(module = '../src/state.ts') {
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
  const icon = { href: '/grid.svg', getAttribute(name) { return this[name] } }
  globalThis.document = { title: '', querySelector: () => icon }
  globalThis.window = { addEventListener() {}, scrollTo() {}, setTimeout }
  try {
    return await import(module)
  } finally {
    hooks.deregister()
  }
}

test('loading, connection errors and generic login never show the console title or icon', async () => {
  const state = await loadDashboard()
  const icon = document.querySelector('link[rel="icon"]')
  const check = async (title = '管理后台 · 登录', href = '/grid.svg') => {
    await nextTick()
    assert.equal(document.title, title)
    assert.equal(icon.href, href)
  }
  genericLogin.value = false
  await check()
  bootError.value = '连接失败'
  booting.value = false
  await check()
  bootError.value = ''
  await check('mosdns-x · 管理登录', '/mark.svg')
  genericLogin.value = true
  state.go('logs/servfail')
  await check()
  session.value = await preview('login')
  await check('mosdns-x · 查询日志', '/mark.svg')
  session.value = null
  await check()
  state.go('overview')
})

test('preview saves its login appearance independently of retention settings', async () => {
  const before = await preview('settings')
  assert.deepEqual(await preview('settings/login'), {generic:false})
  await preview('settings/login', 'PUT', {generic:true})
  await preview('logout','POST',{})
  assert.equal(previewLogin.value,true)
  assert.deepEqual(await preview('settings/login'), {generic:true})
  assert.deepEqual(await preview('settings'),before)
  await preview('settings/login','PUT',{generic:false})
  assert.equal(previewLogin.value,false)
})

test('reapplying a rolling preset refreshes the current minute without loading summary on logs', async t => {
  const state = await loadDashboard()
  state.go('analysis')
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

test('server selection scopes cross-page queries and clears an unsupported user', async () => {
  const { servers, scopeHasDoH, hasDoH, selectedServer, selectedUser, selectedDomain,
          userName, go, page, rankingKind, queryString } = await loadDashboard()
  const old = session.value
  try {
    session.value = await preview('login')
    assert.deepEqual(servers.value.map(s=>s.name), ['主服务','内网服务'])
    assert.equal(selectedServer.value, '')
    selectedServer.value = 'main'
    selectedUser.value = 'demo-0'
    selectedDomain.value = 'example.org'
    go('logs')
    assert.equal(queryString().get('serverId'), 'main')
    assert.equal(queryString().get('userId'), 'demo-0')
    assert.equal(queryString().get('domain'), '=example.org')
    assert.equal(queryString(false).has('serverId'), false)
    selectedServer.value = 'lan'
    assert.equal(scopeHasDoH.value, false)
    assert.equal(hasDoH.value, true)
    assert.equal(selectedUser.value, '')
    assert.equal(userName(''), '-')
    assert.match(userName('missing'), /已删除/)
    go('ranking')
    assert.equal(rankingKind.value, 'domains')
    go('ranking/upstreams')
    assert.equal(page.value, 'ranking')
    assert.equal(rankingKind.value, 'upstreams')
    assert.equal(queryString().get('serverId'), 'lan')
    selectedServer.value = ''
    session.value = { ...session.value, publicURL:'', servers:servers.value.filter(s=>!s.hasDoH) }
    assert.equal(hasDoH.value, false)
    assert.equal(queryString().get('serverId'), 'lan')
    go('users')
    assert.equal(page.value, 'overview')
    assert.equal(listenerLabel({service:'dns',network:'udp',protocol:'UDP'}), 'DNS 查询（UDP）')
    assert.equal(listenerLabel({service:'dns',network:'tcp',protocol:'DoT'}), 'DNS 查询（DoT）')
  } finally {
    session.value = old
    selectedServer.value = selectedUser.value = selectedDomain.value = ''
    go('overview')
  }
})

test('plain DNS resolves retained DoH users on demand and drills down by domain only', async t => {
  const state = await loadDashboard()
  const old = session.value
  const entry = { userId: 'old-user', domain: 'old.example' }
  const signal = new AbortController().signal
  let calls = 0
  t.mock.method(globalThis, 'fetch', async path => {
    assert.equal(path, '/api/v1/users')
    if (++calls === 1) return Response.json({error:'读取失败'}, {status:500})
    return Response.json({users:[{id:entry.userId, name:'原用户'}]})
  })
  try {
    const mixed = await preview('login')
    session.value = {...mixed, publicURL:'', servers:mixed.servers.map(s=>({...s, hasDoH:false}))}
    state.go('logs')
    await state.loadLogUsers([{userId:''}], signal)
    assert.equal(calls, 0)
    await assert.rejects(state.loadLogUsers([entry], signal), /读取失败/)
    assert.match(state.userName(entry.userId), /^历史用户/)
    await state.loadLogUsers([entry], signal)
    assert.equal(state.userName(entry.userId), '原用户')
    assert.match(state.userName('removed'), /^已删除/)
    await state.loadLogUsers([entry], signal)
    assert.equal(calls, 2)
    state.inspectLog(entry)
    assert.equal(state.page.value, 'analysis')
    assert.equal(state.selectedUser.value, '')
    assert.equal(state.queryString().has('userId'), false)
    assert.equal(state.queryString().get('domain'), '=old.example')

    session.value = mixed
    state.inspectLog(entry)
    assert.equal(state.queryString().get('userId'), entry.userId)
  } finally {
    session.value = old
    state.clearFilters()
    state.go('overview')
  }
})

test('security keeps its own IP server across ranges and drops obsolete choices', async () => {
  const state = await loadDashboard()
  const old = session.value
  const mixed = await preview('login')
  try {
    session.value = mixed
    state.go('security')
    assert.equal(state.ipServer.value, '')
    state.selectedServer.value = 'main'
    state.ipServer.value = 'lan'
    state.setPeriod(3600)
    await nextTick()
    assert.equal(state.ipServer.value, 'lan')
    state.setCustom(60, 180)
    await nextTick()
    assert.equal(state.ipServer.value, 'lan')
    assert.equal(state.queryString().get('serverId'), 'main')
    assert.equal(state.queryString(false).has('serverId'), false)
    session.value = {...mixed, servers:[mixed.servers[0], {serverId:'new', hasDoH:false}]}
    assert.equal(state.ipServer.value, '')
    session.value = {...mixed, servers:[mixed.servers[1]]}
    assert.equal(state.ipServer.value, 'lan')
    session.value = null
    assert.equal(state.ipServer.value, '')
  } finally {
    session.value = old
    state.selectedServer.value = ''
    state.setPeriod(86400)
    state.go('overview')
  }
})

test('preview scopes the same requests by server, user and source IP', async () => {
  const range = '?from=' + (Math.floor(Date.now()/1000)-3600) + '&to=' + (Math.floor(Date.now()/1000)+60)
  const summary = suffix => preview('summary'+range+suffix)
  const total = await summary('')
  const main = await summary('&serverId=main')
  const lan = await summary('&serverId=lan')
  assert.equal(total.total, main.total + lan.total)
  assert.ok(lan.total > 0)
  assert.equal(lan.active, 0)
  assert.deepEqual(lan.users, [])
  assert.equal(main.active,total.active)
  assert.equal((await summary('&serverId=lan&userId=demo-0')).total,0)
  assert.ok((await summary('&serverId=main&userId=demo-0')).total>0)
  const logs = await preview('logs'+range+'&serverId=lan')
  assert.ok(logs.items.every(r=>r.serverId==='lan' && !r.userId && r.protocol==='TCP'))
  for(const id of ['main','lan']) {
    const path = 'security/non-doh-ips'+range+'&serverId='+id
    const first = await preview(path)
    const rows = [...first.items]
    for (let page=2; page<=Math.ceil(first.total/10); page++) rows.push(...(await preview(path+'&page='+page)).items)
    assert.equal(rows.length, first.total)
    assert.equal(new Set(rows.map(row=>row.ip)).size,rows.length)
    assert.ok(rows.every(row=>row.serverId===id && (row.ip.startsWith('192.168.1.') || row.ip==='198.51.100.7')))
    assert.ok(rows.some(row=>row.ip.startsWith('192.168.1.')))
    assert.deepEqual(first.locationIPs, ['198.51.100.7'])
    const labels = await preview('ip-locations','POST',{ips:first.locationIPs})
    assert.deepEqual(Object.keys(labels), ['198.51.100.7'])
    assert.equal(labels['198.51.100.7'],'🇨🇳-Guangxi Zhuangzu-Baise-China Telecom')
    const expected = (id==='main'?main:lan).protocols.filter(r=>['TCP','UDP'].includes(r.name))
    assert.equal(rows.reduce((n,row)=>n+row.requests,0),expected.reduce((n,row)=>n+row.count,0))
  }
  const publicIPs = 'security/client-ips'+range
  assert.deepEqual((await preview(publicIPs)).locationIPs, [])
  const expanded = await preview(publicIPs+'&userId=demo-0')
  assert.deepEqual(expanded.locationIPs, expanded.items.map(row=>row.ip))
  assert.deepEqual(logs.locationIPs, logs.items.map(row=>row.details.clientIp).filter(ip=>ip==='198.51.100.7'))
  assert.deepEqual(await preview(publicIPs+'&serverId=lan'),await preview(publicIPs))
  await assert.rejects(summary('&serverId=unknown'),/服务不存在/)
})

test('late summary cannot replace a newer server selection and pure DNS does not wait for users', async t => {
  const state = await loadDashboard()
  state.go('overview')
  const old = session.value
  const calls = []
  let resolveOld
  t.mock.method(globalThis,'fetch',async path=>{
    calls.push(path)
    if (path.includes('/summary?')) {
      const id = new URL(path,'http://localhost').searchParams.get('serverId')
      if (id==='main') return new Promise(resolve=>{resolveOld=resolve})
      return Response.json({ total:4 })
    }
    return Response.json({})
  })
  try {
    session.value = await preview('login')
    state.selectedServer.value = 'main'
    const late = state.refresh()
    state.selectedServer.value = 'lan'
    await state.refresh()
    assert.equal(state.summary.value.total,4)
    resolveOld(Response.json({total:99}))
    await late
    assert.equal(state.summary.value.total,4)
    calls.length=0
    session.value = { ...session.value, publicURL:'', servers:session.value.servers.filter(s=>!s.hasDoH) }
    await state.refresh()
    assert.ok(state.ready.value)
    assert.ok(calls.every(url=>!url.endsWith('/users')))
    assert.ok(calls.some(url=>url.includes('serverId=lan')))
  } finally {
    session.value=old
    state.selectedServer.value=''
  }
})

test('location batches skip empty pages, deduplicate and ignore late or failed responses', async t => {
  const { useLocations } = await loadDashboard('../src/locations.ts')
  const page = ref([])
  const requests = []
  t.mock.method(globalThis, 'fetch', (path, options) => {
    const pending = Promise.withResolvers()
    requests.push({path, ...options, ...pending})
    return pending.promise
  })
  const scope = effectScope()
  t.after(() => scope.stop())
  const labels = scope.run(() => useLocations(() => page.value))
  assert.equal(requests.length, 0)
  page.value = ['8.8.8.8', '8.8.8.8']
  await nextTick()
  assert.equal(requests[0].path, '/api/v1/ip-locations')
  assert.equal(requests[0].method, 'POST')
  assert.deepEqual(JSON.parse(requests[0].body), {ips:['8.8.8.8']})
  page.value = ['1.1.1.1']
  await nextTick()
  assert.ok(requests[0].signal.aborted)
  requests[1].resolve(Response.json({'1.1.1.1':'Current'}))
  await new Promise(setImmediate)
  requests[0].resolve(Response.json({'8.8.8.8':'Previous'}))
  await new Promise(setImmediate)
  assert.deepEqual(labels.value, {'1.1.1.1':'Current'})
  page.value = []
  await nextTick()
  assert.deepEqual(labels.value, {})
  assert.equal(requests.length, 2)
  page.value = ['8.8.4.4']
  await nextTick()
  requests[2].reject(new TypeError('offline'))
  await new Promise(setImmediate)
  assert.deepEqual(labels.value, {})
})

test('answer lookups are per click, retryable and canceled on close', async t => {
  const { useAnswerLocation } = await loadDashboard('../src/locations.ts')
  const requests = []
  t.mock.method(globalThis, 'fetch', (path, options) => {
    const pending = Promise.withResolvers()
    requests.push({path, ...options, ...pending})
    return pending.promise
  })
  const scope = effectScope()
  t.after(() => scope.stop())
  const ip = '14.152.80.98'
  const a = scope.run(() => useAnswerLocation(ip))
  const b = scope.run(() => useAnswerLocation('2606:4700::1111'))
  assert.equal(requests.length, 0)
  const first = a.toggle()
  await a.toggle()
  assert.equal(requests.length, 1)
  assert.equal(requests[0].path, '/api/v1/ip-locations')
  assert.equal(requests[0].method, 'POST')
  assert.deepEqual(JSON.parse(requests[0].body), {ips:[ip]})
  requests[0].resolve(Response.json({[ip]:'🇨🇳-Guangdong-Guangzhou-Example'}))
  await first
  assert.equal(a.label.value, '🇨🇳-Guangdong-Guangzhou-Example')
  assert.equal(b.label.value, '')
  await a.toggle()
  assert.equal(a.label.value, '')
  assert.equal(requests.length, 1)
  const lookup = b.toggle()
  assert.deepEqual(JSON.parse(requests[1].body), {ips:['2606:4700::1111']})
  requests[1].resolve(Response.json({}))
  await lookup
  assert.ok(b.unavailable.value)
  const retry = b.toggle()
  scope.stop()
  assert.ok(requests[2].signal.aborted)
  requests[2].resolve(Response.json({'2606:4700::1111':'late result'}))
  await retry
  assert.equal(b.label.value, '')
})

test('location provider changes invalidate labels, reject in-flight responses and isolate sessions', async t => {
  const { customSource, sourceChanged, useAnswerLocation, useLocations } = await loadDashboard('../src/locations.ts')
  const ip = '8.8.8.8'
  const old = session.value
  session.value = { csrf: 'test', locationSource: 'builtin' }
  const requests = []
  t.mock.method(globalThis, 'fetch', (path, options) => {
    const pending = Promise.withResolvers()
    requests.push({...pending, signal: options.signal})
    return pending.promise
  })
  const response = (label, source, revision) => Response.json({[ip]:label}, {headers:{
    'X-Location-Source':source, 'X-Location-Revision':String(revision),
  }})
  const scope = effectScope()
  t.after(() => { scope.stop(); session.value = old })
  const labels = scope.run(() => useLocations(() => [ip]))
  const answer = scope.run(() => useAnswerLocation(ip))
  assert.equal(customSource.value, false)
  requests[0].resolve(response('Built-in','builtin',0))
  await new Promise(setImmediate)
  assert.equal(labels.value[ip], 'Built-in')
  const late = answer.toggle()
  sourceChanged(true)
  assert.deepEqual(labels.value, {})
  assert.ok(requests[1].signal.aborted)
  requests[1].resolve(response('stale','builtin',0))
  await late
  assert.equal(answer.label.value, '')
  assert.equal(customSource.value, true)
  const fresh = answer.toggle()
  requests[2].resolve(response('Provider A','custom',1))
  await fresh
  assert.equal(answer.label.value, 'Provider A')
  const second = scope.run(() => useLocations(() => [ip]))
  requests[3].resolve(response('Provider B','custom',2))
  await new Promise(setImmediate)
  assert.deepEqual(second.value, {[ip]:'Provider B'})
  assert.equal(answer.label.value, '')
  const last = answer.toggle()
  requests[4].resolve(response('Built-in','builtin',3))
  await last
  assert.equal(customSource.value, false)
  assert.equal(answer.label.value, 'Built-in')
  assert.deepEqual(second.value, {})
  session.value = null
  assert.equal(answer.label.value, '')
})
