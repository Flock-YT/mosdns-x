<script setup lang="ts">
import { ref, computed } from 'vue'
import { CircleAlert, History, UsersRound, Search, Plus, Pencil, Link2, KeyRound, Trash2, Play, Pause, ChevronRight } from '@lucide/vue'
import { api, errorText, type User } from '../api'
import {
  users, summary, refresh, showAddUser, updateUser, go, selectedServer, selectedUser, selectedDomain, notify,
} from '../state'
import { num, stamp } from '../format'
import UserIcon from '../components/UserIcon.vue'
import Empty from '../components/Empty.vue'
import DialogBox from '../components/DialogBox.vue'
import UserLinkDialog from '../components/UserLinkDialog.vue'

const query = ref('')
const filter = ref('all')
const counts = computed(()=>new Map(summary.value?.users.map(u=>[u.name,u.count])))
const visible = computed(()=>users.value.filter(u=>
  u.name.toLowerCase().includes(query.value.trim().toLowerCase())
  && (filter.value==='all' || u.enabled===(filter.value==='enabled'))))
const labels = {rename:'重命名',remove:'删除用户',toggle:'更改状态'}
type Action = keyof typeof labels
const dialog = ref<{key:Action; user:User}>()
const name = ref('')
const linkDialog = ref<{ user: User; change: boolean }>()
const busy = ref(false)
const error = ref('')
function open(key:Action,user:User){
  name.value=user.name
  error.value=''
  dialog.value={key,user}
}
function inspect(id:string,where:'logs'|'overview'){
  selectedServer.value=''
  selectedUser.value=id
  selectedDomain.value=''
  go(where)
}
async function save() {
  if(!dialog.value||busy.value)return
  const {key,user}=dialog.value
  busy.value=true
  const path='users/'+encodeURIComponent(user.id)
  error.value=''
  try{
    if(key==='remove'){
      await api(path,'DELETE')
      updateUser(user,true)
      if(selectedUser.value===user.id) selectedUser.value=''
      notify('用户已删除，链接已失效。')
    } else {
      const body=key==='rename'?{name:name.value.trim()}:{enabled:!user.enabled}
      const result=await api<{user:User}>(path,'PATCH',body)
      updateUser(result.user)
      notify(key==='rename'?'名称已更新。':result.user.enabled?'已恢复访问。':'已停用该用户。')
    }
    dialog.value=undefined
    refresh()
  } catch(e){error.value=errorText(e)}
  finally{busy.value=false}
}
</script>
<template>
  <div class="stack">
    <section class="panel">
      <div class="split panel-title">
        <h2>访问权限 <span class="tag">{{ users.length }}</span></h2>
        <div class="cluster">
          <label class="search"><Search/><input v-model="query" type="search" aria-label="查找用户" placeholder="查找用户" /></label>
          <select v-model="filter" aria-label="用户状态">
            <option value="all">全部状态</option><option value="enabled">已启用</option><option value="disabled">已停用</option>
          </select>
        </div>
      </div>
      <Empty v-if="!users.length" :icon="UsersRound" title="尚未添加用户">
        <button class="btn primary" @click="showAddUser=true"><Plus/>添加第一位用户</button>
      </Empty>
      <Empty v-else-if="!visible.length" title="没有匹配的用户"><button class="link" @click="query='';filter='all'">清除搜索条件</button></Empty>
      <template v-else>
        <div v-for="u of visible" :key="u.id" class="user">
          <div class="row">
            <UserIcon :name="u.name"/>
            <div class="grow">
              <button class="link wrap" title="查看用量" @click="inspect(u.id,'overview')">{{ u.name }}<ChevronRight :size="15" /></button>
              <div><small>{{ summary ? num(counts.get(u.id)||0)+' 次查询' : '统计暂不可用' }}</small></div>
            </div>
          </div>
          <div>
            <span class="badge" :class="{muted:!u.enabled}">{{ u.enabled?'已启用':'已停用' }}</span>
            <div><small>{{ u.lastSeen?'最近查询 '+stamp(u.lastSeen):'创建于 '+stamp(u.createdAt) }}</small></div>
          </div>
          <div class="cluster buttons">
            <button class="btn soft view-link" :aria-label="u.name+' 查看链接'" @click="linkDialog={user:u,change:false}"><Link2/>查看链接</button>
            <button class="icon-btn" :aria-label="u.name+' 查询日志'" title="查询日志" @click="inspect(u.id,'logs')"><History/></button>
            <button class="icon-btn" :aria-label="u.name+' 重命名'" title="重命名" @click="open('rename',u)"><Pencil/></button>
            <button class="icon-btn" :aria-label="u.name+' 更换 Token'" title="更换 Token" @click="linkDialog={user:u,change:true}"><KeyRound/></button>
            <button class="icon-btn red-text" :aria-label="u.name+' 删除'" title="删除" @click="open('remove',u)"><Trash2/></button>
            <button class="btn" @click="open('toggle',u)">
              <Pause v-if="u.enabled" :size="15"/><Play v-else :size="15"/>{{ u.enabled?'停用':'启用' }}
            </button>
          </div>
        </div>
      </template>
    </section>
    <UserLinkDialog v-if="linkDialog" v-bind="linkDialog" @close="linkDialog=undefined"/>
    <DialogBox v-if="dialog" :title="dialog.key==='toggle'?(dialog.user.enabled?'停用用户':'启用用户'):labels[dialog.key]" :busy="busy" @close="dialog=undefined">
      <form class="stack" @submit.prevent="save">
        <div class="row"><UserIcon :name="dialog.user.name"/><b class="wrap">{{ dialog.user.name }}</b></div>
        <div v-if="dialog.key==='rename'"><label for="rename">新名称</label><input id="rename" v-model="name" maxlength="64" required autofocus /></div>
        <p v-else-if="dialog.key==='toggle'">{{ dialog.user.enabled?'所有使用此链接的设备都将失去访问权限，历史统计保留。':'所有持有当前链接的设备都将恢复访问。' }}</p>
        <p v-else>删除后所有使用该链接的设备都将失去访问权限，历史统计按原期限保留。此操作无法撤销。</p>
        <div v-if="error" class="notice danger" role="alert"><CircleAlert/>{{ error }}</div>
        <div class="actions">
          <button type="button" class="btn" :disabled="busy" @click="dialog=undefined">取消</button>
          <button class="btn" :class="dialog.key==='remove'||(dialog.key==='toggle'&&dialog.user.enabled)?'danger':'primary'"
            :disabled="busy||(dialog.key==='rename'&&(!name.trim()||name.trim()===dialog.user.name))">确认{{ dialog.key==='toggle'?(dialog.user.enabled?'停用':'启用'):labels[dialog.key] }}</button>
        </div>
      </form>
    </DialogBox>
  </div>
</template>
<style scoped>
.search{position:relative;margin:0;min-width:0;flex:1}
.search svg{position:absolute;left:11px;top:12px;color:var(--dim)}
.search input {padding-left:36px}
.user {display:grid;grid-template-columns:minmax(0,1fr) minmax(175px,.8fr) auto;align-items:center;gap:15px;padding:18px 0}
.user+.user{border-top:1px solid var(--line)}
.user:last-child{padding-bottom:0}
.user .link{color:var(--ink);font-size:15px;max-width:100%}
.user small{display:block;margin-top:4px}
.buttons{gap:2px;justify-content:flex-end}
.buttons .btn{margin-left:5px}
.buttons .view-link{margin:0 5px 0 0;padding:8px 10px}
@media(max-width:1070px){
 .user {grid-template-columns:1fr 1fr}
 .buttons {grid-column:1/-1;justify-content:flex-start}
 .buttons .btn:last-child{margin-left:auto}
}
@media(max-width:500px){
 .user {grid-template-columns:minmax(0,1fr);gap:9px}
 .buttons {justify-content:space-between;gap:0}
 .buttons .btn:last-child,.buttons .view-link {margin:0;padding:8px;gap:5px}
 .user > div:nth-child(2){display:flex;gap:6px;align-items:center;flex-wrap:wrap}
}
@media(max-width:390px){
 .buttons .view-link svg{display:none}
 .buttons .icon-btn{width:clamp(32px,10vw,38px)}
}
</style>
