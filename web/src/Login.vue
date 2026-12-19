<script setup lang="ts">
import { ref } from 'vue'
import { ArrowRight, Eye, EyeOff, KeyRound, LockKeyhole, ShieldCheck, AlertCircle } from '@lucide/vue'
import { api, session, errorText, type Session } from './api'
import Brand from './components/Brand.vue'
import ThemeButton from './components/ThemeButton.vue'
const password = ref('')
const pending = ref(false)
const shown = ref(false)
const error = ref('')
async function login() {
  if (!password.value || pending.value) return
  error.value = ''
  pending.value = true
  try {
    session.value = await api<Session>('login', 'POST', { password: password.value })
    password.value = ''
  } catch (e) {
    error.value = errorText(e)
  } finally { pending.value = false }
}
</script>
<template>
  <div class="login-screen">
    <div class="login-panel">
      <section class="login-cover">
        <Brand />
        <div class="tagline">
          <span class="eyebrow"><i /> DNS CONTROL</span>
          <h2>每一次解析，<br>都有迹可循。</h2>
          <div>集中管理访问权限，洞察网络流量。</div>
        </div>
        <svg class="network" viewBox="0 0 560 330" fill="none" aria-hidden="true">
          <defs>
            <linearGradient id="orbit"><stop stop-color="#44a4ff"/><stop offset="1" stop-color="#6affd0"/></linearGradient>
            <radialGradient id="glow"><stop stop-color="#70ffd7" stop-opacity=".6"/><stop offset="1" stop-color="#4586ff" stop-opacity="0"/></radialGradient>
          </defs>
          <g transform="translate(275 177) rotate(-19)">
            <ellipse v-for="n in 13" :key="n" :rx="60+n*21" :ry="17+n*9" stroke="url(#orbit)" :opacity="0.52-n*.031" />
            <ellipse rx="228" ry="89" stroke="url(#orbit)" stroke-width="1.6" />
            <ellipse rx="330" ry="58" transform="rotate(35)" stroke="#7aafff" stroke-dasharray="3 5"/>
            <ellipse rx="304" ry="66" transform="rotate(-14)" stroke="url(#orbit)" opacity=".7"/>
            <g v-for="(pos,i) in [[0,0],[190,-49],[-116,-76],[-204,40],[114,77]]" :key="i" :transform="'translate('+pos.join(' ')+')'">
              <circle :r="i ? 34 : 118" fill="url(#glow)" />
              <circle :r="i ? 10 : 32" fill="#62eadb" fill-opacity=".18"/>
              <circle :r="i ? 4 : 14" fill="#abfff6"/>
            </g>
          </g>
        </svg>
        <small><ShieldCheck :size="17" /> 严格白名单保护</small>
      </section>
      <section class="login-form">
        <div class="split theme-place"><Brand /><ThemeButton /></div>
        <form class="stack" @submit.prevent="login">
          <div class="tile"><LockKeyhole :size="23" /></div>
          <div><h1>管理员登录</h1><p>输入管理密码，进入控制台。</p></div>
          <div>
            <input type="hidden" autocomplete="username" value="admin" aria-label="账户" readonly>
            <label for="login-password">管理密码</label>
            <div class="pass-field">
              <KeyRound />
              <input id="login-password" v-model="password" :type="shown ? 'text' : 'password'" autocomplete="current-password"
                placeholder="请输入密码" required autofocus>
              <button class="icon-btn" type="button" :aria-label="shown ? '隐藏密码' : '显示密码'" @click="shown = !shown">
                <EyeOff v-if="shown" /><Eye v-else />
              </button>
            </div>
          </div>
          <div v-if="error" class="notice danger" role="alert"><AlertCircle />{{ error }}</div>
          <button type="submit" class="btn primary" :disabled="pending">
            {{ pending ? '正在验证…' : '登录控制台' }}<ArrowRight />
          </button>
          <details>
            <summary>忘记密码？</summary>
            <p>先停止服务，在同一工作目录使用 <code>mosdns admin-password -c config.yaml</code> 重置密码，然后重新启动服务。</p>
          </details>
        </form>
      </section>
    </div>
  </div>
</template>
<style scoped>
.login-screen {
  display: grid; place-items: center; min-height: 100dvh; padding: 26px;
  background: radial-gradient(ellipse at 92% 10%, var(--aqua), transparent 52%),
    radial-gradient(ellipse at 14% 80%, var(--wash), transparent 60%), var(--bg);
}
.login-panel {
  display: grid; grid-template-columns: 1fr 1fr; width: min(100%, 978px); min-height: 578px;
  box-shadow: 0 30px 86px #0d23471a; border-radius: 29px; overflow: hidden; background: var(--paper);
  border: 1px solid var(--line);
}
.login-cover {
  position: relative; padding: clamp(30px,4vw,54px); isolation: isolate; overflow: hidden;
  background: radial-gradient(ellipse at 93% 45%,#234699 0%,transparent 65%),
    linear-gradient(150deg,#0b1736,#102965 64%,#123f69); color: white;
  display:flex; flex-direction: column; gap: 62px;
}
.login-cover::before {
  position:absolute; inset:0; z-index:-2; content:""; background:radial-gradient(#9fc6ff42 .8px,transparent .9px) 0 0 / 8px 8px;
  mask-image:linear-gradient(25deg,transparent,#000 28%, transparent 49%,#000 90%);
}
.tagline { color:#c9d8f7; line-height:1.8 }
.tagline h2 { color:white; font-size:clamp(31px,3.55vw,47px); font-weight:660; line-height:1.35; margin:12px 0 16px; letter-spacing:-1.3px }
.eyebrow { display:flex; align-items:center; gap:8px; font-size:11px; letter-spacing:2px; color:#87f5df; font-weight:650 }
.eyebrow i {width:22px; height:2px; background:currentColor}
.network { position:absolute; bottom:-8px; width:124%; left:-12%; z-index:-1; max-height:56%; mask-image:linear-gradient(transparent 7%, #000 41%) }
.login-cover small { margin-top:auto; color:#cef8ff; display:flex; gap:7px; align-items:center; font-size:13px }
.login-form { display:grid; place-items:center; position:relative; padding:76px clamp(26px,5vw,70px) 62px }
.theme-place { position:absolute; top:20px; left:24px; right:24px }
.theme-place .brand { visibility:hidden }
.stack { width:100%; gap:23px }
.tile {width:50px;height:50px;border-radius:17px}
h1 { font-size:27px; margin-bottom:8px }
.pass-field {position:relative}
.pass-field > svg {position:absolute; left:15px; top:15px; color:var(--dim)}
.pass-field button {position:absolute;top:5px;right:6px}
.pass-field input,.login-form .primary{min-height:48px}
.pass-field input { padding:10px 48px 10px 44px }
details { font-size:13px;color:var(--dim) }
summary {cursor:pointer;list-style:none;text-align:center}
summary:hover {color:var(--blue)}
details p {margin-top:10px}
@media (max-width:780px){
 .login-cover {display:none}
 .theme-place .brand {visibility:visible}
 .login-panel {width:min(100%,450px);grid-template-columns:100%;min-height:530px}
 .login-screen {padding:15px}
 .login-form {padding:92px 24px 37px}
}
</style>
