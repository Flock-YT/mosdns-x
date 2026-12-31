// Local fixtures for the standalone preview only. All changes live in memory.
import { ref, shallowRef } from 'vue'

const now = () => Math.floor(Date.now()/1000)
const start = now()
const day = 86400
const publicURL = 'https://dns.example.invalid:8443/dns-query'
const servers = [
  {serverId:'main',name:'主服务',hasDoH:true},
  {serverId:'lan',name:'内网服务',hasDoH:false},
]
const listeners = [
  {service:'panel', panelMode:'local', network:'tcp', addr:'127.0.0.1:9090'},
  {service:'dns', serverId:'main',protocol:'DoH',network:'tcp', addr:':8443'},
  {service:'dns', serverId:'main',protocol:'DoH3',network:'udp', addr:':8443'},
  {service:'dns', serverId:'main',protocol:'UDP',network:'udp', addr:'127.0.0.1:5353'},
  {service:'dns', serverId:'lan',protocol:'TCP',network:'tcp', addr:'192.168.1.1:53'},
]
const storage = {bytes:17659800,freeBytes:28041894424,dropped:0,lastError:'',lastDrop:0}
export const session = shallowRef(null)
export const genericLogin = ref(false)
export const booting = ref(true)
export const bootError = ref('')
export const errorText = e => e.message
export function initSession() {
  session.value = {publicURL, servers, listeners, csrf:''}
  booting.value = false
}

let users = ['张三','李四','王小明','陈晨','林夕','赵六'].map((name,i) => ({
  name, id:'demo-'+i, createdAt:start-(174+i)*3600, lastSeen:start-[2,44,15,47,288,1900][i], enabled:i<5,
}))
const tokens = new Map(users.map(user=>[user.id,'preview-'+user.id]))
let serial = users.length
let locationSettings = {custom:false, hasSecret:false}
let settings = {logDays:7, statsDays:30, logEnabled:true}
let statsSince = 0
let logsSince = 0
let historySettings = {enabled:true,retentionDays:7,maxSizeMiB:64}
let historyVersion = 1
let runtimeHistory = [
  [33, 'WARN', 'forward', 'upstream err'], [840, 'INFO', 'core', 'file reloaded'],
  [960, 'ERROR', 'cache', 'lookup cache'], [1879, 'INFO', 'core', 'starting server'],
  [1880, 'INFO', 'forward', 'loading plugin'], [1881, 'INFO', 'core', 'starting web console'],
].map(([ago,level,component,message])=>({time:(start-ago)*1000,level,component,message}))
function runtimeStatus() {
  return {settings:{...historySettings}, active:{...historySettings}, version:String(historyVersion),
    bytes:runtimeHistory.length ? 32768 : 0,oldest:runtimeHistory.at(-1)?.time || 0,dropped:0}
}
const entries = [
  ['管理员登录','控制台',7],['修改保留策略','明细 7 天，汇总 30 天',1800],['停用用户','赵六',1850],
  ['添加用户','李四',29000],['初始化控制台','创建空白名单',547200],
].map(([action,detail,ago])=>({time:start-ago,action,detail}))
function audit(action,detail){ entries.unshift({time:now(),action,detail}) }

// Build one deterministic seven-day trace. Every chart and filter uses these same events.
const domains = [
  'cdn.example.com','api.example.org','sync.example.net','images.example.org','mail.example.net',
  'dev.example.net','files.example.org','media.example.net','time.example.net','video.example.org',
  'cache.example.com','static.example.org',
]
const events = []
let seed = 6034
const random = () => (seed=seed*16807%2147483647)/2147483647
for (let m=0;m<7*1440;m++){
  const spike=39*Math.exp(-(((m-449)/27)**2))
  const count=Math.max(2,Math.floor(13+6*Math.cos(m/67)+4*Math.sin(m/20)+spike+random()*5))
  for(let i=0;i<count;i++){
    const r=random()
    const userIndex=(m>=427 && m<467 && i%3!==0)||r<.35?0:r<.62?1:r<.8?2:r<.92?3:4
    const lan = i%5===4
    const plain = lan || i%7===6
    events.push({
      serverId:lan?'lan':'main',
      time:start-m*60-Math.floor(60*i/count),userId:plain?'':users[userIndex].id,
      domain:domains[random()<.5?userIndex:Math.floor(random()*domains.length)],
      protocol:lan?'TCP':plain?'UDP':i%3?'DoH2':'DoH3', type:['A','A','AAAA','A','AAAA','HTTPS','MX'][i%7],
      rcode:random()<.006?'SERVFAIL':random()<.024?'NXDOMAIN':'NOERROR',
      latencyMs:Math.floor(random()**3*482)/10+.2,
    })
  }
}
// Use reserved documentation addresses to simulate public clients offline.
function demoIP({userId,time}) {
  if(!userId) return time%4 ? '192.168.1.'+(time%18+2) : '198.51.100.7'
  const i = time % (userId === 'demo-0' ? 23 : 5)
  return i % 2 ? '2001:db8:21:abcd::' + i : '192.0.2.' + (i+1)
}
function demoUpstreams(row) {
  if (row.latencyMs < 2 && row.rcode === 'NOERROR') return []
  return row.time%2 ? ['dns.example.net:443（192.0.2.53:443）'] : ['192.0.2.53:53','[2001:db8::53]:853']
}
function withDetails(row) {
  const { domain, type, rcode, time } = row
  const cacheHit = row.latencyMs < 2 && rcode === 'NOERROR'
  const ipv6 = time % 3 === 0
  const supplied = time % 2 === 0
  const details = {
    clientIp: demoIP(row),
    upstreams: demoUpstreams(row),
    incomingEcs: supplied ? (ipv6 ? '2001:db8:21:abcd::/64' : '192.0.2.0/25') : '',
    upstreamEcs: cacheHit || time % 5 === 0 ? '' : (ipv6 ? '2001:db8:21:ab00::/56' : '198.51.100.0/24'),
    forwarded: !cacheHit, cacheHit,
  }
  if (rcode === 'NOERROR') {
    const name = 'edge.example.net.'
    details.answers = type === 'A' || type === 'AAAA' ? [
      { name: domain, type: 'CNAME', value: 'global.example.net.', ttl: 300 },
      { name: 'global.example.net.', type: 'CNAME', value: name, ttl: 120 },
      { name, type, value: type === 'A' ? '203.0.113.12' : '2001:db8::12', ttl: 58 },
      { name, type, value: type === 'A' ? '203.0.113.24' : '2001:db8::24', ttl: 58 },
    ] : [{ name: domain, type, value: type === 'MX' ? '10 mail.example.com.' : '1 . alpn="h2,h3"', ttl: 300 }]
  }
  return { ...row, details }
}
function query(params, logs, clientIPs = false, plainIPs = false) {
  const server=clientIPs?null:params.get('serverId')
  if(server!==null && !servers.some(s=>s.serverId===server))throw Error('服务不存在，请重新选择服务')
  const from=+params.get('from'), to=+params.get('to')
  const user=params.get('userId'), domain=params.get('domain')?.toLowerCase()
  const type=params.get('type'), code=params.get('rcode')
  const cutoff=Math.max(from,logs?logsSince:statsSince, now()-day*(logs?settings.logDays:settings.statsDays))
  const all=events.filter(e=>e.time>=cutoff && e.time<to && !(logs?e.skipLog:false))
  const scoped=server?all.filter(e=>e.serverId===server):all
  const matches=e=>
    (!user || e.userId===user) && (!type || type===e.type) && (!code || code===e.rcode) &&
    (!domain || (domain.startsWith('=') ? e.domain===domain.slice(1) : e.domain.includes(domain)))
  const rows=scoped.filter(matches)
  if(plainIPs) {
    const byIP = new Map()
    for(const row of rows) {
      if(row.userId) continue
      const ip=demoIP(row), key=row.serverId+'/'+ip
      if(!byIP.has(key)) byIP.set(key,{serverId:row.serverId,ip,requests:0})
      byIP.get(key).requests++
    }
    const list=[...byIP.values()].sort((a,b)=>b.requests-a.requests||a.serverId.localeCompare(b.serverId)||a.ip.localeCompare(b.ip))
    const offset=(Number(params.get('page')||1)-1)*10
    return {items:list.slice(offset,offset+10),total:list.length,from:Math.min(cutoff,to),to,storage}
  }
  if(clientIPs) {
    const byUser=new Map(users.map(u=>[u.id,new Map()]))
    for(const row of rows) {
      if(!row.userId) continue
      if(!byUser.has(row.userId)) byUser.set(row.userId,new Map())
      const ips=byUser.get(row.userId), ip=demoIP(row)
      ips.set(ip,(ips.get(ip)||0)+1)
    }
    const list=user ? [...(byUser.get(user)||[])].map(([ip,requests])=>({ip,requests,addresses:0}))
      .sort((a,b)=>b.requests-a.requests||a.ip.localeCompare(b.ip))
      : [...byUser].map(([userId,ips])=>({userId,addresses:ips.size,requests:[...ips.values()].reduce((a,b)=>a+b,0)}))
      .sort((a,b)=>b.addresses-a.addresses||a.userId.localeCompare(b.userId))
    const offset=(Number(params.get('page')||1)-1)*10
    return {items:list.slice(offset,offset+10), total:list.length, from:Math.min(cutoff,to), to, storage}
  }
  if(logs) {
    const i=Number(params.get('cursor'))||0
    return {items:rows.slice(i,i+50).map(withDetails), nextCursor:i+50<rows.length?String(i+50):'', storage}
  }
  const byUpstream = new Map()
  const logCutoff = Math.max(from, logsSince, now()-day*settings.logDays)
  for (const e of events) {
    if (e.time < logCutoff || e.time >= to || e.skipLog || (server && e.serverId !== server) ||
        !matches(e)) continue
    for (const name of demoUpstreams(e)) {
      if (!byUpstream.has(name)) byUpstream.set(name, {name, count:0, success:0, failed:0, avgMs:0})
      const u = byUpstream.get(name)
      u.count++
      if (e.rcode === 'SERVFAIL') u.failed++
      else u.avgMs += (e.latencyMs - u.avgMs) / ++u.success
    }
  }
  const len=to-from
  const step=len<=7200?60:len<=day?600:len<=7*day?3600:len<=31*day?21600:Math.ceil(len/(180*day))*day
  const trend=Array.from({length:Math.ceil(len/step)},(_,i)=>({time:from+i*step,total:0,failed:0,rejected:0}))
  const bin=e=>trend[Math.floor((e.time-from)/step)]
  const heatmap=Array.from({length:168},(_,i)=>({day:Math.floor(i/24),hour:i%24,count:0}))
  const groups={users:{},domains:{},types:{},rcodes:{},protocols:{},failures:{}}
  function add(group,name){group[name]=(group[name]||0)+1}
  let sum=0,rejected=0
  for(const e of rows){
    const date=new Date(e.time*1000)
    heatmap[24*date.getDay()+date.getHours()].count++
    bin(e).total++
    sum+=e.latencyMs
    if(e.userId) add(groups.users,e.userId)
    add(groups.domains,e.domain)
    add(groups.types,e.type)
    add(groups.rcodes,e.rcode)
    add(groups.protocols,e.protocol)
    if(e.rcode==='SERVFAIL'){bin(e).failed++;add(groups.failures,e.domain)}
  }
  const authorized=scoped.filter(e=>e.userId)
  for(let i=0;i<authorized.length;i+=467){bin(authorized[i]).rejected++;rejected++}
  const result={
    upstreams:[...byUpstream.values()].sort((a,b)=>b.count-a.count||a.name.localeCompare(b.name)),
    trend,heatmap,rejected,liveQps:events.filter(e=>(!server||e.serverId===server) && e.time>now()-10).length/10,
    total:rows.length,active:Object.keys(groups.users).length,failed:groups.rcodes.SERVFAIL||0,
    avgMs:sum/(rows.length||1),malformed:Math.floor(rejected/11),
    p95Ms:rows.map(e=>e.latencyMs).sort((a,b)=>a-b)[Math.floor(rows.length*.95)]||0,
    storage,
    caches:[{name:'_default_cache',queries:all.length,hits:Math.round(all.length*.68),lazyHits:Math.round(all.length*.006)}],
  }
  for(const [group,counts] of Object.entries(groups)){
    result[group]=Object.entries(counts).map(([name,count])=>({name,count})).sort((a,b)=>b.count-a.count)
  }
  return result
}

export async function api(path,method='GET',body={}) {
  const [route,search]=path.split('?')
  if(route==='login')return {publicURL,servers,listeners,csrf:''}
  if(route==='logout')return {}
  if(route==='summary')return query(new URLSearchParams(search),false)
  if(route==='logs'||route==='security/non-doh-ips'||route==='security/client-ips'){
    const page=query(new URLSearchParams(search),true,route==='security/client-ips',route==='security/non-doh-ips')
    page.locationIPs=page.items.map(row=>row.ip||row.details?.clientIp).filter(ip=>ip && !ip.startsWith('192.168.'))
    return page
  }
  if(route==='ip-locations')return Object.fromEntries(body.ips.map(ip=>[ip,ip.includes(':')?
    '🇯🇵-Tokyo-Tokyo-Example Network':'🇨🇳-Guangxi Zhuangzu-Baise-China Telecom']))
  if(route==='settings/runtime-logs'){
    if(method==='PUT'){
      if(body.version!==String(historyVersion))throw Error('settings.yaml 已被修改，请重新载入后再保存')
      const {enabled,retentionDays,maxSizeMiB}=body
      historySettings={enabled,retentionDays,maxSizeMiB}
      historyVersion++
    }
    return runtimeStatus()
  }
  if(route==='runtime-logs'){
    const p = new URLSearchParams(search)
    const items = runtimeHistory.filter(row =>
      (!p.get('level')||row.level===p.get('level')) &&
      (!p.get('component')||row.component===p.get('component')) &&
      (!p.get('from') || row.time >= Number(p.get('from'))*1000) &&
      (!p.get('to') || row.time < Number(p.get('to'))*1000) &&
      row.message.includes((p.get('q') || '').toLowerCase()))
    return {items,status:runtimeStatus(),nextCursor:''}
  }
  if(route==='runtime-logs/clear'){
    if(!body.confirm)throw Error('请确认清空运行日志')
    runtimeHistory=[]
    return {}
  }
  if(route==='audit')return {entries:[...entries]}
  if(route==='settings/locations'){
    if(method==='PUT'){
      const {secret,keepSecret,...fields} = body
      locationSettings = {...fields,hasSecret:!!(secret||keepSecret)}
    }
    return structuredClone(locationSettings)
  }
  if(route==='settings/locations/clear')return {}
  if(route==='settings/locations/test')return {label:'离线示例 · 浙江-杭州'}
  if(route==='settings/login'){
    if(method==='PUT'){
      genericLogin.value=body.generic
      audit('修改登录页伪装',body.generic?'开启':'关闭')
    }
    return {generic:genericLogin.value}
  }
  if(route==='settings'){
    if(method==='PUT'){
      const {logEnabled,logDays,statsDays}=body
      settings={logEnabled,logDays,statsDays}
      logsSince=Math.max(logsSince,now()-day*logDays)
      statsSince=Math.max(statsSince,now()-day*statsDays)
      audit('修改保留策略','明细 '+logDays+' 天，汇总 '+statsDays+' 天')
    }
    return {...settings}
  }
  if(route==='clear'){
    if(body.target!=='logs')statsSince=now()+1
    if(body.target!=='stats')logsSince=now()+1
    audit('清理历史数据','离线演示')
    return {}
  }
  if(route==='users' && method==='GET')return {users:users.map(c=>({...c}))}
  if(!route.startsWith('users'))throw Error('离线预览不支持此操作。')
  const id=route.split('/')[1]
  if(body.name && users.some(c=>c.id!==id && c.name.toLowerCase()===body.name.toLowerCase()))
    throw Error('已有同名用户，请换一个名称。')
  let user=users.find(c=>c.id===id)
  if(route.endsWith('/reveal')) {
    audit('查看用户链接',user.name)
    return {user:{...user},url:publicURL+'/'+tokens.get(id)}
  }
  const token = body.token || 'preview-'+crypto.randomUUID()
  if(method==='POST'){
    if(!/^[A-Za-z0-9_-]{8,128}$/.test(token))throw Error('Token 须为 8 到 128 个字符，仅可使用英文字母、数字、短横线和下划线')
    if(tokens.get(id)===token)throw Error('新 Token 不能与当前 Token 相同')
    if([...tokens.values()].includes(token))throw Error('该 Token 已被使用，请换一个')
  }
  if(!id){
    user={id:'demo-'+serial++,name:body.name,enabled:true,lastSeen:0,createdAt:now()}
    users.unshift(user)
  }
  if(method==='DELETE'){
    tokens.delete(id)
    users=users.filter(c=>c.id!==id)
    audit('删除用户',user.name)
    return {}
  }
  if(method==='PATCH'){
    Object.assign(user,body)
    audit(body.name?'重命名用户':body.enabled?'启用用户':'停用用户',user.name)
    return {user:{...user}}
  }
  audit(id?'更换用户 Token':'添加用户',user.name)
  tokens.set(user.id,token)
  user.lastSeen=0
  return {user:{...user},url:publicURL+'/'+token}
}
