// Local fixtures for the standalone preview only. All changes live in memory.
import { ref, shallowRef } from 'vue'

const now = () => Math.floor(Date.now()/1000)
const start = now()
const day = 86400
const publicURL = 'https://dns.example.invalid/dns-query'
const storage = {bytes:17659800,freeBytes:28041894424,dropped:0,lastError:'',lastDrop:0}
export const session = shallowRef(null)
export const booting = ref(true)
export const bootError = ref('')
export const errorText = e => e.message
export function initSession() {
  session.value = {publicURL, csrf:''}
  booting.value = false
}

let clients = ['家中手机','办公电脑','家庭 NAS','客厅电视','随身平板','旧设备'].map((name,i) => ({
  name, id:'demo-'+i, createdAt:start-(174+i)*3600, lastSeen:start-[2,44,15,47,288,1900][i], enabled:i<5,
}))
let serial = clients.length
let settings = {logDays:7, statsDays:30, logEnabled:true}
let statsSince = 0
let logsSince = 0
const entries = [
  ['管理员登录','控制台',7],['修改保留策略','明细 7 天，汇总 30 天',1800],['停用客户端','旧设备',1850],
  ['添加客户端','办公电脑',29000],['初始化管理员','本机命令行',547200],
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
    const device=(m>=427 && m<467 && i%3!==0)||r<.35?0:r<.62?1:r<.8?2:r<.92?3:4
    events.push({
      time:start-m*60-Math.floor(60*i/count),clientId:clients[device].id,
      domain:domains[random()<.5?device:Math.floor(random()*domains.length)],
      protocol:i%3?'DoH':'DoH3', type:['A','A','AAAA','A','AAAA','HTTPS','MX'][i%7],
      rcode:random()<.006?'SERVFAIL':random()<.024?'NXDOMAIN':'NOERROR',
      latencyMs:Math.floor(random()**3*482)/10+.2,
    })
  }
}
function query(params, logs) {
  const from=+params.get('from'), to=+params.get('to')
  const client=params.get('clientId'), domain=params.get('domain')?.toLowerCase()
  const type=params.get('type'), code=params.get('rcode')
  const cutoff=Math.max(from,logs?logsSince:statsSince, now()-day*(logs?settings.logDays:settings.statsDays))
  const all=events.filter(e=>e.time>=cutoff && e.time<to && !(logs?e.skipLog:false))
  const rows=all.filter(e=>
    (!client || e.clientId===client) && (!type || type===e.type) && (!code || code===e.rcode) &&
    (!domain || (domain.startsWith('=') ? e.domain===domain.slice(1) : e.domain.includes(domain))))
  if(logs) {
    const i=Number(params.get('cursor'))||0
    return {items:rows.slice(i,i+50), nextCursor:i+50<rows.length?String(i+50):'', storage}
  }
  const len=to-from
  const step=len<=7200?60:len<=day?600:len<=7*day?3600:len<=31*day?21600:Math.ceil(len/(180*day))*day
  const trend=Array.from({length:Math.ceil(len/step)},(_,i)=>({time:from+i*step,total:0,failed:0,rejected:0}))
  const bin=e=>trend[Math.floor((e.time-from)/step)]
  const heatmap=Array.from({length:168},(_,i)=>({day:Math.floor(i/24),hour:i%24,count:0}))
  const groups={clients:{},domains:{},types:{},rcodes:{},protocols:{},failures:{}}
  function add(group,name){group[name]=(group[name]||0)+1}
  let sum=0,rejected=0
  for(const e of rows){
    const date=new Date(e.time*1000)
    heatmap[24*date.getDay()+date.getHours()].count++
    bin(e).total++
    sum+=e.latencyMs
    add(groups.clients,e.clientId)
    add(groups.domains,e.domain)
    add(groups.types,e.type)
    add(groups.rcodes,e.rcode)
    add(groups.protocols,e.protocol)
    if(e.rcode==='SERVFAIL'){bin(e).failed++;add(groups.failures,e.domain)}
  }
  for(let i=0;i<all.length;i+=467){bin(all[i]).rejected++;rejected++}
  const result={
    trend,heatmap,rejected,liveQps:events.filter(e=>e.time>now()-10).length/10,
    total:rows.length,active:Object.keys(groups.clients).length,failed:groups.rcodes.SERVFAIL||0,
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
  if(route==='login')return {publicURL,csrf:''}
  if(route==='logout')return {}
  if(route==='summary'||route==='logs')return query(new URLSearchParams(search),route==='logs')
  if(route==='audit')return {entries:[...entries]}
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
  if(route==='clients' && method==='GET')return {clients:clients.map(c=>({...c}))}
  if(!route.startsWith('clients'))throw Error('离线预览不支持此操作。')
  const id=route.split('/')[1]
  if(body.name && clients.some(c=>c.id!==id && c.name.toLowerCase()===body.name.toLowerCase()))
    throw Error('已有同名客户端，请换一个名称。')
  let client=clients.find(c=>c.id===id)
  if(!id){
    client={id:'demo-'+serial++,name:body.name,enabled:true,lastSeen:0,createdAt:now()}
    clients.unshift(client)
  }
  if(method==='DELETE'){
    clients=clients.filter(c=>c.id!==id)
    audit('删除客户端',client.name)
    return {}
  }
  if(method==='PATCH'){
    Object.assign(client,body)
    audit(body.name?'重命名客户端':body.enabled?'启用客户端':'停用客户端',client.name)
    return {client:{...client}}
  }
  audit(id?'重置客户端凭证':'添加客户端',client.name)
  client.lastSeen=0
  setTimeout(()=>{
    if(!client.enabled || !clients.includes(client))return
    client.lastSeen=now()
    events.unshift({time:client.lastSeen,clientId:client.id,domain:'example.org',type:'A',rcode:'NOERROR',protocol:'DoH',latencyMs:18,skipLog:!settings.logEnabled})
  },6000)
  return {client:{...client},url:publicURL+'/preview-'+client.id+'-'+now()}
}
