import { test, afterEach } from 'node:test'
import assert from 'node:assert/strict'
import { api, session, initSession, booting, bootError, genericLogin } from '../src/api.ts'

globalThis.window = globalThis
const previousFetch = globalThis.fetch
afterEach(() => {
  globalThis.fetch = previousFetch
  session.value = null
  genericLogin.value = true
})

test('booting without a session presents login, not a connection failure', async () => {
  genericLogin.value = false
  globalThis.fetch = async path => {
    assert.equal(path, '/api/v1/session')
    return Response.json({ error: '请先登录' }, {status: 401})
  }
  await initSession()
  assert.equal(session.value, null)
  assert.equal(booting.value, false)
  assert.equal(bootError.value, '')
  assert.equal(genericLogin.value, true)
})

test('login appearance follows the server on a new visit, logout and session expiry', async () => {
  let style = 'default'
  globalThis.fetch = async path => Response.json({}, {
    status: path.endsWith('/logout') ? 200 : 401, headers: { 'X-Login-Style': style },
  })
  await initSession()
  assert.equal(genericLogin.value, false)
  session.value = {csrf:'local-demo'}
  style = 'generic'
  await api('logout','POST',{})
  assert.equal(genericLogin.value, true)
  session.value = null
  await initSession()
  assert.equal(genericLogin.value, true)
  session.value = {csrf:'other'}
  style = 'default'
  await assert.rejects(api('settings'))
  assert.equal(session.value, null)
  assert.equal(genericLogin.value, false)
})

test('generic login keeps its appearance and only displays neutral errors', async () => {
  for (const [status, message] of [[401,/账号或密码不正确/],[429,/一分钟后重试/],[500,/暂时无法登录/]]) {
    globalThis.fetch = async () => Response.json({error:'internal details'}, {
      status, headers:{'X-Login-Style':'default'},
    })
    await assert.rejects(api('login','POST',{}), message)
    assert.equal(genericLogin.value, true)
  }
  await initSession()
  assert.equal(bootError.value, '暂时无法连接，请稍后重试。')
  assert.equal(booting.value, false)
  globalThis.fetch = async () => { throw new TypeError('offline') }
  await assert.rejects(api('login','POST',{}), /暂时无法连接，请稍后重试/)
})

test('login and user update use same-origin JSON, CSRF is present only on authenticated writes', async () => {
  const record = []
  const data = {csrf:'local-demo', publicURL:'https://dns.example.com/dns-query'}
  globalThis.fetch = async (path, options) => {
    record.push({path, ...options})
    return Response.json(path.endsWith('/login') ? data : {})
  }
  session.value = await api('login','POST',{username:'root',password:'example-only'})
  assert.deepEqual(JSON.parse(record[0].body), {username:'root',password:'example-only'})
  await api('users')
  await api('users/alice','PATCH',{enabled:false})
  await api('users/alice','DELETE')
  assert.deepEqual(record.map(r=>[r.path, r.method, r.headers.get('X-CSRF-Token')]), [
    ['/api/v1/login','POST',null], ['/api/v1/users','GET',null],
    ['/api/v1/users/alice','PATCH',data.csrf], ['/api/v1/users/alice','DELETE',data.csrf],
  ])
  assert.ok(record.every(r => r.credentials==='same-origin' && r.cache==='no-store' && r.redirect==='error'))
  assert.equal(record[2].headers.get('Content-Type'),'application/json')
  assert.deepEqual(JSON.parse(record[2].body),{enabled:false})
})

test('a late error from a prior request cannot end a newer session', async () => {
  globalThis.fetch = async () => Response.json({error:'请重新登录'},{status:401,headers:{'X-Login-Style':'default'}})
  session.value = {csrf:'old',publicURL:''}
  const previous = api('users')
  const current = {csrf:'replacement',publicURL:''}
  session.value = current
  await assert.rejects(previous,/请重新登录/)
  assert.equal(session.value,current)
  assert.equal(genericLogin.value,true)
  await assert.rejects(api('users'),/请重新登录/)
  assert.equal(session.value,null)
  assert.equal(genericLogin.value,false)
})

test('an API validation error preserves the current login', async () => {
  globalThis.fetch = async () => Response.json({error:'用户名不能为空'},{status:400})
  session.value = {csrf:'demo',publicURL:''}
  await assert.rejects(api('users','POST',{}),/用户名不能为空/)
  assert.ok(session.value)
})
