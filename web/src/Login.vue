<script setup lang="ts">
import { ref } from 'vue'
import { ArrowRight, Eye, EyeOff, UserRound, KeyRound, LockKeyhole, AlertCircle } from '@lucide/vue'
import { api, genericLogin, session, errorText, type Session } from './api'
import Brand from './components/Brand.vue'
import ThemeButton from './components/ThemeButton.vue'
const username = ref('')
const password = ref('')
const pending = ref(false)
const shown = ref(false)
const error = ref('')
async function login() {
  if (!username.value || !password.value || pending.value) return
  error.value = ''
  pending.value = true
  try {
    session.value = await api<Session>('login', 'POST', { username: username.value, password: password.value })
    password.value = ''
  } catch (e) {
    error.value = errorText(e)
  } finally { pending.value = false }
}
</script>
<template>
  <div class="login-screen" :class="{ generic: genericLogin }">
    <div class="login-panel">
      <section v-if="!genericLogin" class="login-cover">
        <Brand />
        <p class="tagline">每一次解析，<br>都有迹可循。</p>
        <svg class="network" viewBox="0 0 560 460" fill="none" aria-hidden="true">
          <defs>
            <linearGradient id="orbit"><stop stop-color="#44a4ff"/><stop offset="1" stop-color="#6affd0"/></linearGradient>
            <radialGradient id="glow"><stop stop-color="#70ffd7" stop-opacity=".6"/><stop offset="1" stop-color="#4586ff" stop-opacity="0"/></radialGradient>
          </defs>
          <g transform="translate(280 230) rotate(-22)">
            <ellipse v-for="n in 13" :key="n" :rx="60+n*21" :ry="17+n*9" stroke="url(#orbit)" :opacity="0.52-n*.031" />
            <ellipse rx="228" ry="89" stroke="url(#orbit)" stroke-width="1.6" />
            <ellipse rx="330" ry="58" transform="rotate(35)" stroke="#7aafff" stroke-dasharray="3 5"/>
            <ellipse rx="304" ry="66" transform="rotate(-14)" stroke="url(#orbit)" opacity=".7"/>
            <g v-for="(pos,i) in [[0,0],[168,-60],[-106,-79],[-168,60],[106,79]]" :key="i" :transform="'translate('+pos.join(' ')+')'">
              <circle :r="i ? 34 : 118" fill="url(#glow)" />
              <circle :r="i ? 10 : 32" fill="#62eadb" fill-opacity=".18"/>
              <circle :r="i ? 4 : 14" fill="#abfff6"/>
            </g>
          </g>
        </svg>
      </section>
      <section class="login-form">
        <div v-if="!genericLogin" class="split theme-place"><Brand /><ThemeButton /></div>
        <form class="stack" @submit.prevent="login">
          <h1 v-if="genericLogin"><img src="/grid.svg" width="28" height="28" alt="">管理后台</h1>
          <template v-else>
            <div class="tile"><LockKeyhole :size="23" /></div>
            <h1>管理员登录</h1>
          </template>
          <div>
            <label for="login-username">{{ genericLogin ? '账号' : '管理员账号' }}</label>
            <div class="login-field">
              <UserRound />
              <input id="login-username" v-model="username" type="text" autocomplete="username" autocapitalize="none"
                spellcheck="false" placeholder="请输入账号" required autofocus>
            </div>
          </div>
          <div>
            <label for="login-password">{{ genericLogin ? '密码' : '管理密码' }}</label>
            <div class="login-field">
              <KeyRound />
              <input id="login-password" v-model="password" :type="shown ? 'text' : 'password'" autocomplete="current-password"
                placeholder="请输入密码" required>
              <button class="icon-btn" type="button" :aria-label="shown ? '隐藏密码' : '显示密码'" @click="shown = !shown">
                <EyeOff v-if="shown" /><Eye v-else />
              </button>
            </div>
          </div>
          <div v-if="error" class="notice danger" role="alert"><AlertCircle />{{ error }}</div>
          <button type="submit" class="btn primary" :disabled="pending">
            {{ pending ? '正在验证…' : genericLogin ? '登录' : '登录控制台' }}<ArrowRight v-if="!genericLogin" />
          </button>
          <details>
            <summary>忘记密码？</summary>
            <p v-if="genericLogin">请联系管理员重置密码。</p>
            <p v-else>请在主配置文件的 <code>console</code> 中更新密码或密码哈希，然后重启服务。</p>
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
}
.login-cover::before {
  position:absolute; inset:0; z-index:-2; content:""; background:radial-gradient(#9fc6ff42 .8px,transparent .9px) 0 0 / 8px 8px;
  mask-image:linear-gradient(25deg,transparent,#000 28%, transparent 49%,#000 90%);
}
.login-cover .brand { font-size:24px }
.tagline { margin-top:clamp(48px,6vw,68px); color:white; font-size:clamp(32px,4vw,43px); font-weight:650; line-height:1.38; letter-spacing:-1px }
.tagline::before { content:""; display:block; width:36px; height:3px; border-radius:2px; background:var(--mint); margin-bottom:16px }
.network { position:absolute; width:134%; left:50%; top:77%; transform:translate(-50%,-50%); z-index:-1; mask-image:linear-gradient(transparent 9%,#000 34%) }
.login-form { display:grid; place-items:center; position:relative; padding:68px clamp(26px,5vw,70px) 46px }
.theme-place { position:absolute; top:20px; left:24px; right:24px }
.theme-place .brand { visibility:hidden }
.stack { width:100%; gap:18px }
.tile {width:50px;height:50px;border-radius:17px}
h1 { font-size:27px }
.login-field {position:relative}
.login-field > svg {position:absolute; left:15px; top:15px; color:var(--dim)}
.login-field button {position:absolute;top:5px;right:6px}
.login-field input,.login-form .primary{min-height:48px}
.login-field input { padding:10px 48px 10px 44px }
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
.generic {
  --paper:#fff; --ink:#202328; --dim:#646870; --muted:#747884; --border:#dfdfe2;
  --accent:#292d36; --blue:#454d60; --wash:#eceef3;
  background:#f6f6f6; color:var(--ink);
}
[data-theme=dark] .generic {
  --paper:#202126; --ink:#efeff0; --dim:#bfc1c7; --muted:#a8abb4; --border:#48494f;
  --accent:#414b61; --blue:#c4cee0; --wash:#303542;
  background:#151518;
}
.generic .login-panel {
  grid-template-columns:100%; width:min(100%,354px); min-height:0;
  border:1px solid var(--border); border-radius:14px; box-shadow:0 4px 20px #2023280a;
}
.generic .login-form {padding:32px clamp(22px,7vw,36px) 26px}
.generic .stack {gap:15px}
.generic h1 {text-align:center; font-size:21px; letter-spacing:.4px; margin-bottom:5px}
.generic h1 img {display:block; margin:0 auto 10px}
.generic .login-field input,.generic .primary {min-height:44px;border-radius:7px}
.generic .login-field > svg {top:50%;transform:translateY(-50%);left:12px}
.generic .login-field button {top:50%;transform:translateY(-50%);right:3px}
.generic .login-field input {padding-left:38px}
.generic .primary {margin-top:4px;letter-spacing:3px;font-size:14px;box-shadow:none}
.generic .primary:hover:not(:disabled) {background:#4f586d;box-shadow:none}
.generic details {font-size:12px;text-align:center}
</style>
