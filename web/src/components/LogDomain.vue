<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { CircleHelp, CornerDownRight } from '@lucide/vue'
import AnswerAddress from './AnswerAddress.vue'
import type { LogItem } from '../api'
import { groupAnswers, logEcsRows, logUpstreams } from '../logAnswers'

const props = defineProps<{ row: LogItem }>()
defineEmits<{ inspect: [] }>()
const records = computed(() => groupAnswers(props.row.domain, props.row.details?.answers))
const id = useId()
const anchor = ref<HTMLElement>()
const tip = ref<HTMLElement>()
const open = ref(false)
function close() { open.value = false }
function focusOut(e: FocusEvent) {
  // Safari may send a null relatedTarget when clicking a button inside the panel.
  if (e.relatedTarget && !anchor.value?.contains(e.relatedTarget as Node)) close()
}
function outside(e: Event) {
  if (!anchor.value?.contains(e.target as Node)) close()
}
function escape(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  if (tip.value?.contains(document.activeElement)) anchor.value?.querySelector('button')?.focus({ preventScroll: true })
  close()
}
watch(open, (visible, _, cleanup) => {
  if (!visible || !anchor.value || !tip.value) return
  const trigger = anchor.value
  const box = tip.value
  function position() {
    const rect = trigger.getBoundingClientRect()
    if (rect.bottom <= 0 || rect.top >= window.innerHeight) return close()
    box.style.maxHeight = ''
    box.style.bottom = ''
    box.style.top = ''
    const below = window.innerHeight - rect.bottom
    const above = below < box.offsetHeight + 12 && rect.top > below
    box.style.left = Math.max(12, Math.min(rect.left - 16, window.innerWidth - box.offsetWidth - 12)) + 'px'
    box.style.maxHeight = Math.max(0, (above ? rect.top : below) - 12) + 'px'
    if (above) box.style.bottom = window.innerHeight - rect.top + 'px'
    else box.style.top = rect.bottom + 'px'
  }
  position()
  window.addEventListener('scroll', position)
  window.addEventListener('resize', close)
  document.addEventListener('pointerdown', outside)
  document.addEventListener('keydown', escape)
  cleanup(() => {
    window.removeEventListener('scroll', position)
    window.removeEventListener('resize', close)
    document.removeEventListener('pointerdown', outside)
    document.removeEventListener('keydown', escape)
  })
}, { flush: 'post' })
</script>

<template>
  <div class="domain">
    <div class="anchor" ref="anchor" @focusout="focusOut" @pointerenter="e => { if (e.pointerType === 'mouse') open = true }"
         @pointerleave="e => { if (e.pointerType === 'mouse') close() }">
      <button class="link wrap" :aria-label="'分析域名 ' + row.domain" :aria-expanded="open" :aria-controls="open ? id : undefined"
              @focus="open = true" @click="$emit('inspect')">{{ row.domain }}</button>
      <button class="info" aria-label="解析详情" :aria-expanded="open" :aria-controls="open ? id : undefined"
              @click="open = !open"><CircleHelp :size="17" /></button>
      <span v-if="row.details?.cacheHit" class="tag">缓存命中</span>
      <div v-if="open" :id="id" ref="tip" class="tip" role="group" aria-label="解析详情">
        <div class="split">
          <b>解析详情</b>
          <span v-if="row.details" class="tag" :class="{miss:!row.details.cacheHit}">{{ row.details.cacheHit ? '缓存命中' : '缓存未命中' }}</span>
        </div>
        <template v-if="row.details">
          <div class="ecs">
            <template v-for="rowEcs in logEcsRows(row.details)" :key="rowEcs.label">
              <span>{{ rowEcs.label }}</span>
              <code><small v-if="rowEcs.family">{{ rowEcs.family }}</small>{{ rowEcs.value }}</code>
            </template>
            <span>转发到的上游</span>
            <div class="upstreams">
              <code v-for="addr in logUpstreams(row.details)" :key="addr">{{ addr }}</code>
            </div>
          </div>
          <section v-if="records.chain.length">
            <b>CNAME 解析链</b>
            <code>{{ row.domain }}</code>
            <div class="record" v-for="(answer, i) of records.chain" :key="i">
              <CornerDownRight :size="15"/><code>{{ answer.value.replace(/\.$/, '') || '.' }}</code><small>TTL {{ answer.ttl }} s</small>
            </div>
          </section>
          <section v-if="records.addresses.length">
            <b>返回地址</b>
            <div class="record" v-for="(answer, i) of records.addresses" :key="i">
              <span>{{ answer.type }}</span>
              <AnswerAddress :key="answer.value" :ip="answer.value"/>
              <small>TTL {{ answer.ttl }} s</small>
            </div>
          </section>
          <section v-if="records.other.length">
            <b>应答记录</b>
            <div class="record" v-for="(answer, i) of records.other" :key="i">
              <span>{{ answer.type }}</span>
              <div v-if="answer.type === 'A' || answer.type === 'AAAA'">
                <small>{{ answer.name }}</small>
                <AnswerAddress :key="answer.value" :ip="answer.value"/>
              </div>
              <code v-else><small>{{ answer.name }}</small><br>{{ answer.value }}</code><small>TTL {{ answer.ttl }} s</small>
            </div>
          </section>
          <section v-if="!row.details.answers?.length"><small>{{ row.rcode }} · 无应答记录</small></section>
        </template>
        <small v-else>此条日志未记录解析详情</small>
      </div>
    </div>
  </div>
</template>

<style scoped>
.domain {min-width:0}
.anchor {display:flex;align-items:center;gap:5px 8px;flex-wrap:wrap;width:fit-content;max-width:100%;padding-block:6px;margin-block:-6px}
.link {max-width:100%;border-radius:3px}
.info {display:none;color:var(--dim)}
.tag {font-size:11px;padding:2px 6px;border-radius:5px;white-space:nowrap}
.miss {background:var(--bg);color:var(--dim)}
.tip {
  position:fixed;z-index:9;width:min(425px,100vw - 24px);overflow:auto;overscroll-behavior:contain;
  background:var(--paper);border:1px solid var(--border);border-radius:14px;padding:15px 17px;
  box-shadow:0 10px 36px #0b1b4130,0 2px 6px #0b1b4110;font-size:13px;overflow-wrap:anywhere;
}
.split {font-size:14px;margin-bottom:10px}
.ecs {display:grid;grid-template-columns:max-content minmax(0,1fr);gap:5px 14px}
.ecs span {color:var(--dim)}
.upstreams {display:grid;gap:4px;grid-template-columns:minmax(0,1fr)}
.ecs small {display:inline-block;margin-right:6px;padding:0 5px;border-radius:4px;background:var(--wash);color:var(--blue);font-size:11px}
@media(max-width:420px){
  .ecs {grid-template-columns:minmax(0,1fr);gap:2px}
  .ecs code + span {margin-top:6px}
}
section {display:grid;gap:6px;border-top:1px solid var(--line);margin-top:12px;padding-top:10px}
.record {display:grid;grid-template-columns:auto minmax(0,1fr) auto;align-items:baseline;gap:8px}
.record > :first-child {color:var(--blue);font-size:12px;font-weight:600}
.record .lucide {align-self:center}
.record > small {white-space:nowrap}
@media(max-width:1100px){.link{font-size:15px}}
@media(any-pointer:coarse),(hover:none){.info{display:grid;place-items:center;min-width:28px;height:28px}}
</style>
