<script lang="ts">
export const clearLabels = { logs: '查询明细', stats: '汇总统计', all: '查询明细和汇总统计' }
export type ClearTarget = keyof typeof clearLabels
</script>

<script setup lang="ts">
import { ref } from 'vue'
import { Database } from '@lucide/vue'
import { api, errorText } from '../api'
import { notify, refresh } from '../state'
import DialogBox from './DialogBox.vue'

const props = defineProps<{ target: ClearTarget }>()
const emit = defineEmits<{ close: [] }>()
const busy = ref(false)
const error = ref('')

async function clearData() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await api('clear', 'POST', { target: props.target, confirm: true })
    notify('已清除' + clearLabels[props.target] + '。')
    emit('close')
    void refresh()
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <DialogBox :busy="busy" :title="'确认清除' + clearLabels[target]" @close="emit('close')">
    <div class="stack">
      <div class="notice warn"><Database/>
        <span>将清除所有服务的全部{{ clearLabels[target] }}，包括今天的数据，不受筛选条件限制。<template v-if="target !== 'stats'">来源 IP 记录和上游排行也会清除。</template><template v-if="target === 'logs'">汇总统计将保留。</template><template v-else-if="target === 'stats'">查询明细、来源 IP 记录和上游排行将保留。</template>此操作无法撤销。</span>
      </div>
      <div v-if="error" class="notice danger" role="alert">{{ error }}</div>
      <div class="actions">
        <button class="btn" :disabled="busy" @click="emit('close')">取消</button>
        <button class="btn danger" :disabled="busy" @click="clearData">确认清除</button>
      </div>
    </div>
  </DialogBox>
</template>
