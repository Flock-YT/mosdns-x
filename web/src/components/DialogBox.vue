<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref, useId } from 'vue'
import { X } from '@lucide/vue'
const props = defineProps<{title: string; busy?: boolean}>()
const emit = defineEmits<{close: []}>()
const el = ref<HTMLDialogElement>()
const titleId = useId()
function close() { if (!props.busy) emit('close') }
onMounted(() => el.value?.showModal())
onBeforeUnmount(() => el.value?.close())
</script>
<template>
  <dialog ref="el" :aria-labelledby="titleId" @cancel.prevent="close">
    <div class="dialog-head split">
      <h2 :id="titleId">{{ title }}</h2>
      <button class="icon-btn" type="button" aria-label="关闭" :disabled="busy" @click="close"><X /></button>
    </div>
    <slot />
  </dialog>
</template>
<style scoped>
dialog {
  padding: 22px 24px 26px;
  border: 1px solid var(--line);
  border-radius: 22px;
  background: var(--paper);
  color: var(--ink);
  box-shadow: 0 24px 80px #0c16313d;
  width: min(480px, 94vw);
  max-width: 100%;
  max-height: 94dvh;
  animation: enter .2s ease-out;
}
dialog::backdrop { background: #09183370; backdrop-filter: blur(5px); }
.dialog-head { margin-bottom: 20px; }
h2 { font-size: 19px }
</style>
