<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Check, CircleAlert, Copy, KeyRound, LoaderCircle } from '@lucide/vue'
import DialogBox from './DialogBox.vue'
import { api, errorText, type Credential, type User } from '../api'
import { refresh, updateUser } from '../state'

const props = defineProps<{ user?: User; change?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const name = ref(props.user?.name ?? '')
const token = ref('')
const issued = ref<Credential>()
const editing = ref(!props.user || !!props.change)
const busy = ref(false)
const error = ref('')
const copied = ref(false)
const link = ref<HTMLTextAreaElement>()
const title = computed(() => !editing.value ? '专属链接' : props.user ? '更换 Token' : '添加用户')
const path = props.user ? 'users/' + encodeURIComponent(props.user.id) : 'users'

async function submit(reveal = false) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const endpoint = reveal ? path + '/reveal' : props.user ? path + '/reset' : path
    const body = reveal ? {} : props.user ? { token: token.value } : { name: name.value.trim(), token: token.value }
    issued.value = await api<Credential>(endpoint, 'POST', body)
    editing.value = false
    token.value = ''
    copied.value = false
    if (!reveal) {
      updateUser(issued.value.user)
      refresh()
    }
  } catch (e) { error.value = errorText(e) }
  finally { busy.value = false }
}
onMounted(() => { if (!editing.value) submit(true) })

async function copy() {
  if (!issued.value) return
  try {
    await navigator.clipboard.writeText(issued.value.url)
    copied.value = true
    error.value = ''
  } catch {
    link.value?.focus()
    link.value?.select()
    error.value = '当前浏览器无法自动复制，请手动复制选中的完整链接。'
  }
}
</script>

<template>
  <DialogBox :title="title" :busy="busy" @close="emit('close')">
    <div class="stack">
      <div v-if="error" role="alert" class="notice danger"><CircleAlert />{{ error }}</div>
      <form v-if="editing" class="stack" autocomplete="off" @submit.prevent="submit()">
        <div v-if="!user">
          <label for="name">用户名</label>
          <input id="name" v-model="name" autofocus placeholder="例如 张三" maxlength="64" required />
        </div>
        <div v-else class="notice warn"><KeyRound /><div>「{{ user.name }}」的原链接将立即失效，历史统计保留。请更新所有设备的 DNS 设置。{{ user.enabled ? '' : '该用户仍将保持停用。' }}</div></div>
        <div>
          <label for="user-token">{{ user ? '新 Token' : 'Token' }} <small>选填</small></label>
          <input id="user-token" v-model="token" :autofocus="!!user" autocomplete="off" autocapitalize="none"
            spellcheck="false" placeholder="留空随机生成（推荐）" aria-describedby="token-rule" />
          <small id="token-rule">8 至 128 位，支持大小写字母、数字、短横线和下划线。</small>
        </div>
        <div class="actions">
          <button class="btn" type="button" :disabled="busy" @click="emit('close')">取消</button>
          <button class="btn" :class="user ? 'danger' : 'primary'" :disabled="busy || !name.trim()">
            <LoaderCircle v-if="busy" class="spin" />{{ user ? '确认更换' : '保存' }}
          </button>
        </div>
      </form>
      <div v-else-if="busy" class="row" role="status"><LoaderCircle class="spin" />正在读取链接…</div>
      <template v-else-if="issued">
        <div class="split">
          <b class="wrap">{{ issued.user.name }}</b>
          <span class="badge" :class="{muted:!issued.user.enabled}">{{ issued.user.enabled ? '已启用' : '已停用' }}</span>
        </div>
        <div>
          <label for="current-token">Token</label>
          <input id="current-token" readonly :value="issued.url.slice(issued.url.lastIndexOf('/')+1)" @focus="($event.target as HTMLInputElement).select()" />
        </div>
        <div>
          <label for="user-link">DoH 专属链接</label>
          <textarea id="user-link" ref="link" :value="issued.url" readonly rows="3" spellcheck="false" @focus="link?.select()" />
          <small>请将完整链接填入设备的加密 DNS 设置。请勿与他人共享。</small>
        </div>
        <div class="actions">
          <button v-if="user" class="link" @click="editing=true; error=''; issued=undefined">更换 Token</button>
          <button class="btn soft" @click="copy"><Check v-if="copied" /><Copy v-else />{{ copied ? '已复制' : '复制链接' }}</button>
          <button class="btn primary" @click="emit('close')">完成</button>
        </div>
      </template>
    </div>
  </DialogBox>
</template>

<style scoped>
small {display:block;margin-top:6px}
label small {display:inline;font-weight:400}
.actions .link {margin-right:auto}
textarea {display:block;width:100%;padding:10px 12px;border:1px solid var(--border);border-radius:10px;resize:vertical;
  color:var(--ink);background:var(--bg);font:14px/1.5 ui-monospace,monospace;overflow-wrap:anywhere}
</style>
