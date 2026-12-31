<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import {
  Activity, BarChart3, CheckCircle2, CircleAlert,
  LayoutDashboard, ListFilter, ScrollText, LoaderCircle, LogOut, Menu, UsersRound, Plus,
  RefreshCw, Settings2, ShieldHalf, UserRound, X,
} from '@lucide/vue'
import { api, session, booting, bootError, initSession, errorText } from './api'
import {
  pages, page, hasDoH, scopeHasDoH, busy, error, refreshed, summary, useConsole, refresh, ready,
  notify, message, showAddUser, go, type Page,
} from './state'
import { time } from './format'
import Login from './Login.vue'
import Brand from './components/Brand.vue'
import ThemeButton from './components/ThemeButton.vue'
import Scope from './components/Scope.vue'
import StorageNotice from './components/StorageNotice.vue'

const UserLinkDialog = defineAsyncComponent(() => import('./components/UserLinkDialog.vue'))
const sections = {
  overview: { icon: LayoutDashboard, view: defineAsyncComponent(() => import('./pages/Overview.vue')) },
  analysis: { icon: Activity, view: defineAsyncComponent(() => import('./pages/Analysis.vue')) },
  ranking: { icon: BarChart3, view: defineAsyncComponent(() => import('./pages/Rankings.vue')) },
  logs: { icon: ListFilter, view: defineAsyncComponent(() => import('./pages/Logs.vue')) },
  runtime: { icon: ScrollText, view: defineAsyncComponent(() => import('./pages/RuntimeLogs.vue')) },
  users: { icon: UsersRound, view: defineAsyncComponent(() => import('./pages/Users.vue')) },
  security: { icon: ShieldHalf, view: defineAsyncComponent(() => import('./pages/Security.vue')) },
  settings: { icon: Settings2, view: defineAsyncComponent(() => import('./pages/Settings.vue')) },
}
const nav = computed<{ label: string; keys: Page[] }[]>(() => [
  { label: '数据洞察', keys: ['overview', 'analysis', 'ranking', 'logs'] },
  { label: '管理', keys: hasDoH.value ? ['users', 'security', 'runtime', 'settings'] : ['security', 'runtime', 'settings'] },
])
const drawer = ref(false)
const menuButton = ref<HTMLButtonElement>()
const closeButton = ref<HTMLButtonElement>()
const narrow = matchMedia('(max-width: 920px)')
const resetDrawer = () => { drawer.value = false }
watch(drawer, async open => {
  await nextTick()
  if (open) closeButton.value?.focus()
  else menuButton.value?.focus()
})
narrow.addEventListener('change',resetDrawer)
onBeforeUnmount(()=>narrow.removeEventListener('change',resetDrawer))
const leaving = ref(false)
const hasScope = computed(() => !['settings','runtime'].includes(page.value))
async function logout() {
  leaving.value = true
  const before = session.value
  try {
    await api('logout', 'POST', {})
    if (session.value !== before) return
    session.value = null
    drawer.value = false
    go('overview')
  } catch (e) { notify(errorText(e)) }
  finally { leaving.value = false }
}
watch([page, session], resetDrawer)
useConsole()
onMounted(initSession)
</script>

<template>
  <div v-if="booting || bootError" class="boot stack" role="status">
    <LoaderCircle v-if="booting" aria-label="加载中" class="spin" />
    <template v-else><p>{{ bootError }}</p><button class="btn" @click="initSession"><RefreshCw />重试</button></template>
  </div>
  <Login v-else-if="!session" />
  <div v-else class="shell" :class="{ drawer }" @keydown.esc="drawer = false">
    <button v-if="drawer" aria-label="收起菜单" class="scrim" @click="drawer = false" />
    <aside>
      <div class="split mast"><a href="#overview" @click="drawer=false"><Brand /></a><button ref="closeButton" class="icon-btn mobile" aria-label="关闭菜单" @click="drawer = false"><X /></button></div>
      <nav aria-label="控制台导航">
        <div v-for="group in nav" :key="group.label">
          <span>{{ group.label }}</span>
          <a v-for="key in group.keys" :key="key" :href="'#' + key" :aria-current="key === page ? 'page' : undefined" @click="drawer=false">
            <component :is="sections[key].icon" :size="19" />{{ pages[key] }}
          </a>
        </div>
      </nav>
      <div class="account row">
        <span class="tile"><UserRound /></span>管理员
        <button class="icon-btn push" title="退出登录" aria-label="退出登录" :disabled="leaving" @click="logout"><LogOut /></button>
      </div>
    </aside>
    <main :inert="drawer">
      <header class="row">
        <button ref="menuButton" class="icon-btn mobile" aria-label="打开菜单" :aria-expanded="drawer" @click="drawer = true"><Menu :size="22" /></button>
        <h1>{{ pages[page] }}</h1>
        <div class="row push tools">
          <span v-if="refreshed && !error && ['overview','users'].includes(page)" class="sync small row">
            <i />{{ time(refreshed,true) }} 更新
          </span>
          <button class="icon-btn" aria-label="刷新数据" title="刷新数据" :disabled="busy" @click="refresh()"><RefreshCw :class="{spin:busy}" /></button>
          <ThemeButton />
          <button v-if="(page === 'overview' && scopeHasDoH) || page === 'users'" class="btn primary" @click="showAddUser = true">
            <Plus />添加用户
          </button>
        </div>
      </header>
      <div class="content stack">
        <Scope v-if="hasScope" />
        <div v-if="error" class="notice danger" role="alert">
          <CircleAlert /><div class="grow">{{ error }}<template v-if="summary"> 仍在显示 {{ time(refreshed,true) }} 的数据。</template></div>
          <button class="link" @click="refresh()">重试</button>
        </div>
        <StorageNotice v-if="summary" :storage="summary.storage" :hide-link="page==='settings'" />
        <component v-if="ready && (summary || ['logs','users','settings','runtime'].includes(page))" :is="sections[page].view" />
        <div v-else-if="!error" class="stack" aria-label="加载中" role="status">
          <div class="skeleton" /><div class="grid two"><div class="skeleton" /><div class="skeleton" /></div>
        </div>
      </div>
    </main>
    <UserLinkDialog v-if="hasDoH && showAddUser" @close="showAddUser=false" />
    <Transition><div v-if="message" class="toast row" role="status"><CheckCircle2 />{{ message }}</div></Transition>
  </div>
</template>

<style scoped>
.boot {min-height:100dvh;align-content:center;justify-items:center;padding:24px}
.shell {--rail:222px;display:grid;grid-template-columns:var(--rail) minmax(0,1fr)}
aside {display:flex;flex-direction:column;height:100dvh;min-height:0;overflow:auto;position:sticky;top:0;padding:28px 19px 22px;background:var(--paper);border-right:1px solid var(--line);z-index:8}
.mast {margin:0 7px 36px}
nav > div {margin-bottom:31px}
nav span {color:var(--dim);font-size:12px;font-weight:550;display:block;padding:0 14px 9px;letter-spacing:.6px}
nav a {display:flex;align-items:center;gap:13px;font-weight:510;padding:13px 15px;border-radius:12px;margin-bottom:4px;color:var(--dim);position:relative}
nav a:hover {background:var(--bg);color:var(--ink)}
nav a[aria-current] {color:var(--blue);background:var(--wash);font-weight:630}
nav a[aria-current]::after {content:"";position:absolute;right:13px;background:var(--blue);border-radius:50%;width:6px;height:6px}
.account {margin-top:auto;padding-top:17px;border-top:1px solid var(--line);font-weight:550}
.account .tile {border-radius:50%}
main {min-width:0;width:100%;max-width:1600px;margin:auto auto 0;align-self:start;margin-top:0;padding:0 clamp(22px,3vw,52px) 44px}
header {min-height:91px;gap:10px}
.sync {margin-right:12px;gap:8px}
.sync i {display:block;background:var(--teal);height:6px;width:6px;border-radius:50%;box-shadow:0 0 0 4px var(--aqua)}
.tools {gap:4px}
.tools .primary { margin-left:10px }
.mobile,.scrim {display:none}
.toast {position:fixed;bottom:25px;left:50%;transform:translateX(-50%);background:var(--ink);color:var(--paper);border-radius:12px;box-shadow:0 10px 32px #09112436;max-width:90%;width:max-content;padding:12px 18px;z-index:10}
.v-enter-active,.v-leave-active {transition:opacity .22s}
.v-enter-from,.v-leave-to {opacity:0}
@media (max-width:1120px){
 .shell {--rail:190px}
 aside {padding:24px 12px}
 .mast {margin:0 4px 30px}
 main {padding-inline:22px}
}
@media (max-width:920px) {
 .shell {display:block}
 .mobile {display:flex}
 header {min-height:76px}
 aside {display:none;position:fixed;inset:0 auto 0 0; width: min(270px,90vw);padding:17px;background:var(--paper)}
 .drawer aside {display:flex;animation:enter .18s}
 .drawer .scrim {display:block;background:#081a3991;position:fixed;inset:0;z-index:7}
 .sync {display:none}
}
@media(max-width:640px){
 main {padding:0 14px 28px}
 header {gap:2px;margin-inline:-5px;min-height:69px}
 h1 {font-size:19px;white-space:nowrap}
 .tools {gap:0}
 .tools .primary {font-size:12px;padding:7px 9px;gap:4px;margin:0 5px}
}
@media(max-width:365px){ h1{font-size:16px} .tools .primary{margin:0;padding-inline:6px} }
</style>
